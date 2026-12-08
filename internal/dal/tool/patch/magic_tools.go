package patch

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/syntax"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	magicMaxReadLines          = 160
	magicMaxTextChars          = 8000
	magicMaxSearchHits         = 20
	magicReplaceContextLines   = 2
	magicMaxReplacePreviewLine = 9
	magicMaxReplacePreviewChar = 1600
	magicMaxReplaceMatchLines  = 10
	magicMaxDraftBytes         = 16 << 20
)

var (
	magicHasGutterRE      = regexp.MustCompile(`(?m)^(?:\d*│|\d*\t)`)
	magicExplicitGutterRE = regexp.MustCompile(`^\d*│|^\d+\t`)
)

var magicApplyTools = []model.Tool{
	{
		Name:        "read",
		Description: "Read numbered lines from the current draft.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"start_line":{"type":"integer","minimum":1,"description":"First line, 1-based."},"end_line":{"type":"integer","minimum":1,"description":"Last line, inclusive."}},"required":["start_line","end_line"],"additionalProperties":false}`),
	},
	{
		Name:        "search",
		Description: "Find lines containing a literal substring in the current draft.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"description":"Literal substring to find."}},"required":["query"],"additionalProperties":false}`),
	},
	{
		Name:        "replace",
		Description: "Replace exact text in the current draft.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"old_string":{"type":"string","description":"Exact text, including any whitespace you want to match."},"new_string":{"type":"string","description":"Replacement text; empty to delete."},"replace_all":{"type":"boolean","description":"Default false. Set true only to replace every occurrence in the draft."}},"required":["old_string","new_string"],"additionalProperties":false}`),
	},
}

type appliedReplace struct {
	old         string
	replacement string
	all         bool
	at          int
	line        int
}

type replaceInput struct {
	old        string
	newText    string
	hasOld     bool
	hasNew     bool
	replaceAll bool
}

type replaceOutcome struct {
	content string
	step    appliedReplace
	message string
}

func spliceReplacement(text string, step appliedReplace) string {
	if step.all {
		return strings.ReplaceAll(text, step.old, step.replacement)
	}
	return text[:step.at] + step.replacement + text[step.at+len(step.old):]
}

func lineNumberAt(text string, offset int) int {
	if offset <= 0 {
		return 1
	}
	return 1 + strings.Count(text[:min(offset, len(text))], "\n")
}

func findGutterMatch(text, old string) (int, int, bool) {
	if !magicHasGutterRE.MatchString(old) {
		return 0, 0, false
	}
	oldLines := strings.Split(old, "\n")
	parts := make([]string, len(oldLines))
	for i, line := range oldLines {
		parts[i] = gutterLinePattern(line, i == 0)
	}
	re, err := regexp.Compile("(?m)" + strings.Join(parts, `\n`))
	if err != nil {
		return 0, 0, false
	}
	first := re.FindStringIndex(text)
	if first == nil || first[0] == first[1] {
		return 0, 0, false
	}
	if re.FindStringIndex(text[first[0]+1:]) != nil {
		return 0, 0, false
	}
	return first[0], first[1] - first[0], true
}

func gutterLinePattern(line string, first bool) string {
	gutter := magicExplicitGutterRE.FindString(line)
	tab := gutter == "" && strings.HasPrefix(line, "\t")
	boundary := ""
	if first && (gutter != "" || tab) {
		boundary = "^"
	}
	if gutter != "" {
		return boundary + regexp.QuoteMeta(line[len(gutter):])
	}
	if tab {
		return boundary + `\t?` + regexp.QuoteMeta(line[1:])
	}
	return boundary + regexp.QuoteMeta(line)
}

func draftAnchor(lines []string, from, to int) string {
	start := from - 1
	end := min(len(lines), to, start+magicMaxReadLines)
	out := magicNumberedLines(lines, start, end-1, magicMaxTextChars, 0)
	if len(out) < to-from+1 {
		return strings.Join(out, "\n") + "\n⋮ Use read for more draft lines."
	}
	return strings.Join(out, "\n")
}

func stripWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func whitespaceLead(text, old string) (string, bool) {
	compact := stripWhitespace(old)
	if compact == "" {
		return "", false
	}
	flat := stripWhitespace(text)
	at := strings.Index(flat, compact)
	if at < 0 || strings.Contains(flat[at+1:], compact) {
		return "", false
	}
	lines := magicFileLines(text)
	offset := 0
	from := 0
	for i, line := range lines {
		offset += len(stripWhitespace(line))
		if from == 0 && offset > at {
			from = i + 1
		}
		if offset >= at+len(compact) {
			return draftAnchor(lines, from, i+1), true
		}
	}
	return "", false
}

func missingAnchor(text, old, replacement string) string {
	if text == "" {
		return "old_string not found. The draft is empty; pass old_string: \"\" to write initial content."
	}
	if at, length, ok := findGutterMatch(text, old); ok {
		lines := magicFileLines(text)
		from := lineNumberAt(text, at)
		to := lineNumberAt(text, at+length-1)
		return "old_string not found. The line-number gutter was copied. Remove it from both strings and copy only the text after │:\n" + draftAnchor(lines, from, to)
	}
	if lead, ok := whitespaceLead(text, old); ok {
		return "old_string not found. Whitespace differs. Copy the exact text after │:\n" + lead
	}
	if replacement != "" {
		if at := strings.Index(text, replacement); at >= 0 {
			return fmt.Sprintf("old_string not found. new_string is already present on line %d. Check if this change was already applied.", lineNumberAt(text, at))
		}
	}
	return "old_string not found. Search for a short fragment, then read and copy the exact text."
}

func replaceAllWithLocations(text string, step appliedReplace) (string, string) {
	count := 0
	line := step.line
	nl := nextNewlineFrom(text, step.at)
	var lines []int
	for off := step.at; off <= len(text)-len(step.old); {
		idx := strings.Index(text[off:], step.old)
		if idx < 0 {
			break
		}
		matchAt := off + idx
		count++
		line, nl = recordMatchLine(&lines, text, matchAt, line, nl)
		off = matchAt + len(step.old)
	}
	content := strings.ReplaceAll(text, step.old, step.replacement)
	capped := len(lines) > magicMaxReplaceMatchLines
	if capped {
		lines = lines[:magicMaxReplaceMatchLines]
	}
	return content, formatReplaceAllMessage(count, lines, capped)
}

func nextNewlineFrom(text string, pos int) int {
	if pos < 0 || pos >= len(text) {
		return -1
	}
	nl := strings.IndexByte(text[pos:], '\n')
	if nl < 0 {
		return -1
	}
	return pos + nl
}

func recordMatchLine(lines *[]int, text string, matchAt, line, nl int) (int, int) {
	if len(*lines) > magicMaxReplaceMatchLines {
		return line, nl
	}
	for nl >= 0 && nl < matchAt {
		line++
		nl = nextNewlineFrom(text, nl+1)
	}
	if len(*lines) == 0 || (*lines)[len(*lines)-1] != line {
		*lines = append(*lines, line)
	}
	return line, nl
}

func formatReplaceAllMessage(count int, lines []int, capped bool) string {
	matchWord := "matches"
	if count == 1 {
		matchWord = "match"
	}
	lineWord := "lines"
	if len(lines) == 1 {
		lineWord = "line"
	}
	nums := make([]string, len(lines))
	for i, n := range lines {
		nums[i] = strconv.Itoa(n)
	}
	suffix := ""
	if capped {
		suffix = ", …"
	}
	return fmt.Sprintf("Replaced %d %s (original %s %s%s).", count, matchWord, lineWord, strings.Join(nums, ", "), suffix)
}

func alignRuneStart(s string, pos int) int {
	for pos < len(s) && !utf8.RuneStart(s[pos]) {
		pos++
	}
	return pos
}

func alignRuneEnd(s string, pos int) int {
	for pos > 0 && pos < len(s) && !utf8.RuneStart(s[pos]) {
		pos--
	}
	return pos
}

func replacementPreviewStart(content string, at, line int) (int, int, bool) {
	editedLineStart := 0
	if at > 0 {
		if nl := strings.LastIndexByte(content[:at], '\n'); nl >= 0 {
			editedLineStart = nl + 1
		}
	}
	cropped := at-editedLineStart > magicMaxReplacePreviewChar/2
	if cropped {
		from := alignRuneStart(content, max(0, at-magicMaxReplacePreviewChar/4))
		return from, line - 1, true
	}
	from := editedLineStart
	first := line - 1
	for range magicReplaceContextLines {
		if from <= 0 {
			break
		}
		prev := 0
		if from > 1 {
			if nl := strings.LastIndexByte(content[:from-1], '\n'); nl >= 0 {
				prev = nl + 1
			}
		}
		if editedLineStart-prev > magicMaxReplacePreviewChar/3 {
			break
		}
		from = prev
		first--
	}
	return from, first, false
}

func replacementPreview(content string, step appliedReplace) string {
	if content == "" {
		return "The draft is empty."
	}
	from, first, cropped := replacementPreviewStart(content, step.at, step.line)
	to := replacementPreviewEnd(content, from, step.at+len(step.replacement))
	lines := magicFileLines(content[from:to])
	if cropped && len(lines) > 0 {
		lines[0] = "…" + lines[0]
	}
	return strings.Join(magicNumberedLines(lines, 0, len(lines)-1, magicMaxReplacePreviewChar, first), "\n")
}

func replacementPreviewEnd(content string, from, editedEnd int) int {
	to := from
	after := 0
	limit := min(len(content), from+magicMaxReplacePreviewChar+1)
	for range magicMaxReplacePreviewLine {
		if to >= limit {
			break
		}
		if to >= editedEnd {
			if after >= magicReplaceContextLines {
				break
			}
			after++
		}
		if nl := strings.IndexByte(content[to:], '\n'); nl < 0 {
			to = limit
		} else {
			to = min(to+nl+1, limit)
		}
	}
	return alignRuneEnd(content, to)
}

func applyReplace(text string, in replaceInput) (replaceOutcome, string) {
	if !in.hasNew {
		return replaceOutcome{}, "new_string is required; pass \"\" to delete."
	}
	if !in.hasOld {
		return replaceOutcome{}, "old_string is required."
	}
	old := strings.ReplaceAll(in.old, "\r\n", "\n")
	replacement := strings.ReplaceAll(in.newText, "\r\n", "\n")
	if strings.IndexByte(old, 0) >= 0 || strings.IndexByte(replacement, 0) >= 0 {
		return replaceOutcome{}, "NUL bytes are not allowed in text edits."
	}
	if in.replaceAll && strings.TrimSpace(old) == "" {
		return replaceOutcome{}, "replace_all cannot be used on whitespace-only old_string."
	}
	if old == replacement {
		return replaceOutcome{}, "old_string and new_string are identical."
	}
	if old == "" {
		return applyEmptyDraftReplace(text, replacement)
	}
	return applyAnchoredReplace(text, old, replacement, in.replaceAll)
}

func applyEmptyDraftReplace(text, replacement string) (replaceOutcome, string) {
	if text != "" {
		return replaceOutcome{}, "old_string must not be empty when the draft is non-empty."
	}
	if len(replacement) > magicMaxDraftBytes {
		return replaceOutcome{}, "Replacement exceeds the 16 MiB draft limit."
	}
	step := appliedReplace{old: "", replacement: replacement, all: false, at: 0, line: 1}
	return replaceOutcome{
		content: replacement,
		step:    step,
		message: "Wrote initial draft.\nDraft near the edit:\n" + replacementPreview(replacement, step),
	}, ""
}

func exceedsDraftLimit(baseLen, oldLen, newLen, count int) bool {
	delta := newLen - oldLen
	if delta <= 0 {
		return false
	}
	remaining := magicMaxDraftBytes - baseLen
	return remaining < 0 || count > remaining/delta
}

func applyAnchoredReplace(text, old, replacement string, all bool) (replaceOutcome, string) {
	at := strings.Index(text, old)
	if at < 0 {
		return replaceOutcome{}, missingAnchor(text, old, replacement)
	}
	line := lineNumberAt(text, at)
	if !all && strings.Contains(text[at+len(old):], old) {
		return replaceOutcome{}, fmt.Sprintf("old_string matches more than once (first on line %d). Include more context or pass replace_all: true.", line)
	}
	matches := 1
	if all {
		matches = strings.Count(text[at:], old)
	}
	if exceedsDraftLimit(len(text), len(old), len(replacement), matches) {
		return replaceOutcome{}, "Replacement exceeds the 16 MiB draft limit."
	}
	step := appliedReplace{old: old, replacement: replacement, all: all, at: at, line: line}
	if all {
		content, msg := replaceAllWithLocations(text, step)
		return replaceOutcome{
			content: content,
			step:    step,
			message: fmt.Sprintf("%s\nDraft near the first edit:\n%s", msg, replacementPreview(content, step)),
		}, ""
	}
	content := spliceReplacement(text, step)
	return replaceOutcome{
		content: content,
		step:    step,
		message: fmt.Sprintf("Replaced text on line %d.\nDraft near the edit:\n%s", line, replacementPreview(content, step)),
	}, ""
}

func readBufferLines(text string, startLine, endLine int) (string, string) {
	if startLine < 1 || endLine < 1 {
		return "", "start_line and end_line must be >= 1."
	}
	if text == "" {
		return "The draft is empty.", ""
	}
	lines := magicFileLines(text)
	start := startLine - 1
	if start >= len(lines) || endLine <= start {
		return "", fmt.Sprintf("Invalid range for %d lines.", len(lines))
	}
	end := min(len(lines), endLine, start+magicMaxReadLines)
	out := magicNumberedLines(lines, start, end-1, magicMaxTextChars, 0)
	last := start + len(out)
	more := ""
	if last < min(endLine, len(lines)) {
		more = fmt.Sprintf("\n⋮ Read again starting at line %d.", last+1)
	}
	return fmt.Sprintf("Lines %d-%d of %d:\n%s%s", start+1, last, len(lines), strings.Join(out, "\n"), more), ""
}

func searchBuffer(text, query string) (string, string) {
	if query == "" {
		return "", "query must not be empty."
	}
	lines := magicFileLines(text)
	var matches []string
	total := 0
	for i, line := range lines {
		at := strings.Index(line, query)
		if at < 0 {
			continue
		}
		total++
		if len(matches) >= magicMaxSearchHits {
			continue
		}
		from := alignRuneStart(line, max(0, at-100))
		to := alignRuneEnd(line, min(len(line), from+300))
		left, right := "", ""
		if from > 0 {
			left = "…"
		}
		if to < len(line) {
			right = "…"
		}
		matches = append(matches, fmt.Sprintf("%d│%s%s%s", i+1, left, line[from:to], right))
	}
	if total == 0 {
		return "No matches.", ""
	}
	return fmt.Sprintf("%d matches:\n%s", total, strings.Join(matches, "\n")), ""
}

func syntaxParses(ctx context.Context, path, code string) (syntax.Report, bool, error) {
	src := []byte(code)
	if len(src) == 0 {
		src = []byte("\n")
	}
	report, supported, err := syntax.Check(ctx, path, src)
	if err != nil {
		return report, false, err
	}
	if !supported || report.Stopped {
		return report, true, nil
	}
	return report, !report.SyntaxErrors, nil
}

type syntaxDiagInput struct {
	path      string
	original  string
	display   string
	applied   []appliedReplace
	errorLine int
	masker    tool.Masker
}

func diagnoseBufferSyntax(ctx context.Context, in syntaxDiagInput) (string, error) {
	if len(in.applied) == 0 {
		return "", nil
	}
	draft := in.original
	lastGood := -1
	for i := 0; i+1 < len(in.applied); i++ {
		step, ok := unmaskAppliedStep(in.applied[i], in.masker)
		if ok {
			draft = spliceStepIfPresent(draft, step)
		}
		_, clean, err := syntaxParses(ctx, in.path, draft)
		if err != nil {
			return "", err
		}
		if clean {
			lastGood = i
		}
	}
	step := in.applied[lastGood+1]
	lines := magicFileLines(in.display)
	if len(lines) == 0 {
		return fmt.Sprintf("The draft first stopped parsing after replace #%d (then at line %d).", lastGood+2, step.line), nil
	}
	near := max(0, min(step.line-1, len(lines)-1))
	contextLines := magicNumberedLines(lines, max(0, near-3), min(len(lines)-1, near+5), magicMaxTextChars, 0)
	if in.errorLine > 0 {
		return fmt.Sprintf("The draft first stopped parsing after replace #%d (then at line %d; syntax error near line %d). Current lines near that location:\n%s", lastGood+2, step.line, in.errorLine, strings.Join(contextLines, "\n")), nil
	}
	return fmt.Sprintf("The draft first stopped parsing after replace #%d (then at line %d). Current lines near that location:\n%s", lastGood+2, step.line, strings.Join(contextLines, "\n")), nil
}

func unmaskAppliedStep(step appliedReplace, masker tool.Masker) (appliedReplace, bool) {
	if masker == nil {
		return step, true
	}
	old, err := masker.UnmaskStrict(step.old)
	if err != nil {
		return step, false
	}
	rep, err := masker.UnmaskStrict(step.replacement)
	if err != nil {
		return step, false
	}
	step.old, step.replacement = old, rep
	return step, true
}

func spliceStepIfPresent(draft string, step appliedReplace) string {
	if step.old == "" {
		if draft == "" {
			return step.replacement
		}
		return draft
	}
	if step.all {
		return strings.ReplaceAll(draft, step.old, step.replacement)
	}
	idx := strings.Index(draft, step.old)
	if idx < 0 {
		return draft
	}
	return draft[:idx] + step.replacement + draft[idx+len(step.old):]
}
