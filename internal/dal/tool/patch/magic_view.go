package patch

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	magicContextLines      = 12
	magicFallbackHeadLines = 40
	magicFallbackTailLines = 20
	magicMaxBlockLines     = 150
	magicMaxDistinctHits   = 5
	magicNearLines         = 3
	magicRepeatSample      = 3
	magicMinFileLines      = 200
	magicMinOmittedShare   = 0.5
	magicMinOmittedGap     = 8
)

var (
	magicSpaceRunRE        = regexp.MustCompile(`\s+`)
	magicCodeSpanRE        = regexp.MustCompile("`([^`\\n]+)`")
	magicIdentifierRE      = regexp.MustCompile(`[A-Za-z_$][\w$]*[a-z0-9][A-Z][\w$]*|[A-Za-z$][\w$]*_[\w$]+|[A-Za-z_$][\w$]*(?:(?:\.|::)[A-Za-z_$][\w$]*)+`)
	magicLineRefRE         = regexp.MustCompile(`(?i)\b(?:lines?|lns?)\s+(\d+(?:\s*(?:,|-|–|to|through|and)\s*\d+)*)`)
	magicLineSpanRE        = regexp.MustCompile(`(\d+)(?:\s*(?:-|–|to|through)\s*(\d+))?`)
	magicElisionRE         = regexp.MustCompile(`\.{3}|…`)
	magicCloserRE          = regexp.MustCompile(`^[\])}]`)
	magicOpenerRE          = regexp.MustCompile(`[[({]\s*$`)
	magicQualifiedScopeRE  = regexp.MustCompile(`^(?:[A-Za-z_$][\w$]*::)+([A-Za-z_$][\w$]*)$`)
	magicQualifiedMemberRE = regexp.MustCompile(`^[A-Z][\w$]*\.([A-Za-z_$][\w$]*)$`)
	magicDistinctiveMemRE  = regexp.MustCompile(`[a-z0-9][A-Z]|_|^[A-Z][A-Z0-9_]+$`)
	magicNonWordRE         = regexp.MustCompile(`\W+`)
)

type magicFileView struct {
	text       string
	totalLines int
	partial    bool
}

type magicLineSpan struct {
	from int
	to   int
}

func squeezeSpaces(text string) string {
	return strings.TrimSpace(magicSpaceRunRE.ReplaceAllString(text, " "))
}

func magicFileLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if strings.HasSuffix(content, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func truncateRunes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func magicNumberedLines(lines []string, from, to, limit, offset int) []string {
	if limit <= 0 {
		limit = math.MaxInt
	}
	out := make([]string, 0, max(0, to-from+1))
	for i := from; i <= to && i < len(lines); i++ {
		prefix := fmt.Sprintf("%d│", i+offset+1)
		line := lines[i]
		remaining := limit - len(prefix)
		if len(line) > remaining {
			if len(out) == 0 && remaining > 1 {
				out = append(out, prefix+truncateRunes(line, remaining-1)+"…")
			}
			break
		}
		out = append(out, prefix+line)
		limit -= len(prefix) + len(line) + 1
	}
	return out
}

type fragmentCollector struct {
	seen map[string]bool
	out  []string
}

func (c *fragmentCollector) add(text string) {
	for _, part := range magicElisionRE.Split(text, -1) {
		fragment := squeezeSpaces(part)
		if len(magicNonWordRE.ReplaceAllString(fragment, "")) >= 3 && !c.seen[fragment] {
			c.seen[fragment] = true
			c.out = append(c.out, fragment)
		}
	}
}

func (c *fragmentCollector) addQualified(name string) {
	trimmed := strings.TrimSpace(name)
	if idx := strings.IndexByte(trimmed, '('); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	m := magicQualifiedScopeRE.FindStringSubmatch(trimmed)
	if m == nil {
		m = magicQualifiedMemberRE.FindStringSubmatch(trimmed)
	}
	if m == nil {
		return
	}
	member := m[1]
	c.add(member + "(")
	if magicDistinctiveMemRE.MatchString(member) {
		c.add(member)
	}
}

func namedFragments(change string) []string {
	c := fragmentCollector{seen: make(map[string]bool)}
	for line := range strings.SplitSeq(change, "\n") {
		c.add(line)
	}
	for _, m := range magicCodeSpanRE.FindAllStringSubmatch(change, -1) {
		span := m[1]
		c.add(span)
		c.addQualified(span)
		if strings.HasSuffix(span, ")") {
			if idx := strings.IndexByte(span, '('); idx >= 0 {
				c.add(span[:idx+1])
			}
		}
	}
	stripped := magicCodeSpanRE.ReplaceAllString(change, " ")
	for _, name := range magicIdentifierRE.FindAllString(stripped, -1) {
		c.add(name)
		c.addQualified(name)
	}
	return c.out
}

func numberedSpans(change string, lineCount int) []magicLineSpan {
	var spans []magicLineSpan
	for _, ref := range magicLineRefRE.FindAllStringSubmatch(change, -1) {
		for _, m := range magicLineSpanRE.FindAllStringSubmatch(ref[1], -1) {
			if span, ok := parseLineSpan(m, lineCount); ok {
				spans = append(spans, span)
			}
		}
	}
	return spans
}

func parseLineSpan(m []string, lineCount int) (magicLineSpan, bool) {
	a, err := strconv.Atoi(m[1])
	if err != nil {
		return magicLineSpan{}, false
	}
	b := a
	if m[2] != "" {
		b, err = strconv.Atoi(m[2])
		if err != nil {
			return magicLineSpan{}, false
		}
	}
	from, to := min(a, b), max(a, b)
	if from < 1 || from > lineCount {
		return magicLineSpan{}, false
	}
	return magicLineSpan{from: from - 1, to: min(to, lineCount) - 1}, true
}

func lineIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

func blockEnd(lines []string, start, maxLines int) int {
	trimmedStart := strings.TrimSpace(lines[start])
	if trimmedStart == "" || (magicCloserRE.MatchString(trimmedStart) && !magicOpenerRE.MatchString(trimmedStart)) {
		return start
	}
	indent := lineIndent(lines[start])
	limit := min(len(lines), start+maxLines)
	end := start
	for i := start + 1; i < limit; i++ {
		nextEnd, stop := stepBlockEnd(lines, i, indent, start, end)
		end = nextEnd
		if stop {
			break
		}
	}
	return end
}

func stepBlockEnd(lines []string, idx, indent, start, end int) (int, bool) {
	line := lines[idx]
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return end, false
	}
	depth := lineIndent(line)
	if depth > indent {
		return idx, false
	}
	if depth < indent || end == start {
		return end, true
	}
	if trimmed == "{" && !strings.HasSuffix(strings.TrimRight(lines[end], " \t"), ";") {
		return idx, false
	}
	if !magicCloserRE.MatchString(trimmed) {
		return end, true
	}
	return idx, !magicOpenerRE.MatchString(line)
}

func fragmentHits(lines []string, change string) [][]int {
	squeezed := make([]string, len(lines))
	for i, line := range lines {
		squeezed[i] = squeezeSpaces(line)
	}
	var hits [][]int
	for _, frag := range namedFragments(change) {
		var found []int
		for i, line := range squeezed {
			if strings.Contains(line, frag) {
				found = append(found, i)
			}
		}
		if len(found) > 0 {
			hits = append(hits, found)
		}
	}
	return hits
}

func namedSpans(lines []string, change string) []magicLineSpan {
	hits := fragmentHits(lines, change)
	if len(hits) == 0 {
		return nil
	}
	spanOf := func(line int) magicLineSpan {
		return magicLineSpan{from: line, to: blockEnd(lines, line, magicMaxBlockLines)}
	}
	allFew := true
	for _, found := range hits {
		if len(found) > magicMaxDistinctHits {
			allFew = false
			break
		}
	}
	if allFew {
		var spans []magicLineSpan
		for _, found := range hits {
			for _, line := range found {
				spans = append(spans, spanOf(line))
			}
		}
		return spans
	}
	return colocateNamedSpans(lines, hits, spanOf)
}

type spanColocator struct {
	on       [][]int
	reaching [][]int
	reach    func(int) magicLineSpan
	spanOf   func(int) magicLineSpan
}

func colocateNamedSpans(lines []string, hits [][]int, spanOf func(int) magicLineSpan) []magicLineSpan {
	c := spanColocator{
		on:       make([][]int, len(lines)),
		reaching: make([][]int, len(lines)),
		spanOf:   spanOf,
		reach: func(line int) magicLineSpan {
			return magicLineSpan{
				from: max(0, line-magicNearLines),
				to:   min(len(lines)-1, blockEnd(lines, line, magicMaxBlockLines)+magicNearLines),
			}
		},
	}
	for fragID, found := range hits {
		for _, line := range found {
			c.on[line] = append(c.on[line], fragID)
			r := c.reach(line)
			for i := r.from; i <= r.to; i++ {
				c.reaching[i] = append(c.reaching[i], fragID)
			}
		}
	}
	var spans []magicLineSpan
	for fragID, found := range hits {
		spans = c.appendFragmentSpans(spans, fragID, found)
	}
	return spans
}

func (c spanColocator) appendFragmentSpans(spans []magicLineSpan, fragID int, found []int) []magicLineSpan {
	if len(found) <= magicMaxDistinctHits {
		for _, line := range found {
			spans = append(spans, c.spanOf(line))
		}
		return spans
	}
	hasOther := func(ids []int) bool {
		return slices.ContainsFunc(ids, func(id int) bool { return id != fragID })
	}
	var together []int
	for _, line := range found {
		if hasOther(c.reaching[line]) {
			together = append(together, line)
			continue
		}
		r := c.reach(line)
		if slices.ContainsFunc(c.on[r.from:r.to+1], hasOther) {
			together = append(together, line)
		}
	}
	chosen := together
	if len(chosen) == 0 {
		chosen = found[:min(magicRepeatSample, len(found))]
	}
	for _, line := range chosen {
		spans = append(spans, c.spanOf(line))
	}
	return spans
}

func renderExcerpt(lines []string, shown []magicLineSpan) magicFileView {
	var out []string
	next := 0
	for _, span := range shown {
		if span.from > next {
			out = append(out, fmt.Sprintf("⋮ lines %d-%d not shown", next+1, span.from))
		}
		out = append(out, magicNumberedLines(lines, span.from, span.to, math.MaxInt, 0)...)
		next = span.to + 1
	}
	if next < len(lines) {
		out = append(out, fmt.Sprintf("⋮ lines %d-%d not shown", next+1, len(lines)))
	}
	return magicFileView{text: strings.Join(out, "\n"), totalLines: len(lines), partial: true}
}

func excerptView(lines []string, change string) (magicFileView, bool) {
	if len(lines) < magicMinFileLines {
		return magicFileView{}, false
	}
	named := append(numberedSpans(change, len(lines)), namedSpans(lines, change)...)
	if len(named) == 0 {
		return magicFileView{}, false
	}
	last := len(lines) - 1
	spans := make([]magicLineSpan, 0, len(named)+2)
	for _, s := range named {
		spans = append(spans, magicLineSpan{
			from: max(0, s.from-magicContextLines),
			to:   min(last, s.to+magicContextLines),
		})
	}
	spans = append(spans, magicLineSpan{0, magicContextLines - 1}, magicLineSpan{last - magicContextLines + 1, last})
	slices.SortFunc(spans, func(a, b magicLineSpan) int { return a.from - b.from })
	shown := mergeLineSpans(spans)
	shownCount := 0
	for _, s := range shown {
		shownCount += s.to - s.from + 1
	}
	if float64(len(lines)-shownCount) < float64(len(lines))*magicMinOmittedShare {
		return magicFileView{}, false
	}
	return renderExcerpt(lines, shown), true
}

func mergeLineSpans(spans []magicLineSpan) []magicLineSpan {
	var shown []magicLineSpan
	for _, span := range spans {
		if len(shown) > 0 && span.from <= shown[len(shown)-1].to+magicMinOmittedGap+1 {
			shown[len(shown)-1].to = max(shown[len(shown)-1].to, span.to)
			continue
		}
		shown = append(shown, span)
	}
	return shown
}

func magicFileViews(content, change string, limit int) []magicFileView {
	if limit <= 0 {
		limit = math.MaxInt
	}
	lines := magicFileLines(content)
	if len(lines) == 0 {
		return []magicFileView{{text: "", totalLines: 0, partial: false}}
	}
	var views []magicFileView
	if partial, ok := excerptView(lines, change); ok && len(partial.text) <= limit {
		views = append(views, partial)
	}
	if len(content) <= limit {
		text := strings.Join(magicNumberedLines(lines, 0, len(lines)-1, math.MaxInt, 0), "\n")
		if len(text) <= limit {
			views = append(views, magicFileView{text: text, totalLines: len(lines), partial: false})
		}
	}
	if len(views) == 0 {
		views = append(views, fallbackPreview(lines, limit))
	}
	return views
}

func fallbackPreview(lines []string, limit int) magicFileView {
	half := max(1, limit/2)
	head := strings.Join(magicNumberedLines(lines, 0, min(len(lines), magicFallbackHeadLines)-1, half, 0), "\n")
	tailStart := max(magicFallbackHeadLines, len(lines)-magicFallbackTailLines)
	tail := strings.Join(magicNumberedLines(lines, tailStart, len(lines)-1, half, 0), "\n")
	var parts []string
	for _, p := range []string{head, "⋮ Open more of the file with read or search.", tail} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	text := strings.Join(parts, "\n")
	if len(text) > limit {
		text = ""
	}
	return magicFileView{text: text, totalLines: len(lines), partial: true}
}
