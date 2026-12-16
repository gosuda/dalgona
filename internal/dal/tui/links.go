package tui

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type pendingRow struct {
	text, root string
	summary    *row
	tail       *wrappedLine
}

type wrappedLine struct {
	width, budget int
	text          string
	starts        []int
	spans         []linkSpan
}

func (m *model) linkRoot() string {
	cwd := m.thread.cwd
	if m.conn.remote != "" || !filepath.IsAbs(cwd) || m.envValue("SSH_CONNECTION") != "" || m.envValue("SSH_TTY") != "" {
		return ""
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return ""
	}
	return root
}

func fileTarget(root, path string) string {
	if root == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = root + string(filepath.Separator) + path
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return fileURI(resolved)
}

func fileURI(resolved string) string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	target := url.URL{Scheme: "file", Host: host, Path: filepath.ToSlash(resolved)}
	return target.String()
}

type linkSpan struct {
	start, end int
	open       string
}

const linkChar = `[^\s\p{Z}\p{C}"'\x60<>]`

var (
	pathLocation  = regexp.MustCompile(`:[0-9]+$`)
	linkToken     = regexp.MustCompile(`(?:^|[\s\p{Z}"'\x60<]|\x1b\[[0-9;:]*m)((?:https?://|\.{0,2}[/\\]|[A-Za-z]:[/\\]|\\\\)` + linkChar + `*)`)
	linkContinues = regexp.MustCompile("^" + linkChar)
)

type linkCut struct {
	at      int
	partial bool
}

type linkCuts []linkCut

func (cuts *linkCuts) fit(s *screenState, text string, width, offset int) string {
	fit := s.fitText(text, width)
	if cuts != nil && fit.omitted != "" && strings.ContainsAny(fit.text, `/\`) {
		*cuts = append(*cuts, linkCut{at: offset + fit.kept, partial: linkContinues.MatchString(fit.omitted)})
	}
	return fit.text
}

func tokenEnd(start, end int, cuts []linkCut) int {
	stop := end + 1
	for _, cut := range cuts {
		if start < cut.at && cut.at < stop {
			stop, end = cut.at, cut.at
			if cut.partial {
				end = start
			}
		}
	}
	return end
}

type linkCandidate struct {
	start, end int
	web        bool
}

func linkCandidates(line string, cuts ...linkCut) []linkCandidate {
	if !strings.ContainsAny(line, `/\`) {
		return nil
	}
	var found []linkCandidate
	for _, match := range linkToken.FindAllStringSubmatchIndex(line, -1) {
		start, end := match[2], tokenEnd(match[2], match[3], cuts)
		if start == end {
			continue
		}
		if c, ok := classifyToken(line[start:end]); ok {
			c.start, c.end = start, start+c.end
			found = append(found, c)
		}
	}
	return found
}

func classifyToken(token string) (linkCandidate, bool) {
	if strings.HasPrefix(token, "http") {
		token = strings.TrimRight(token, ".,;:!?")
		u, err := url.Parse(token)
		return linkCandidate{end: len(token), web: true}, err == nil && u.Hostname() != ""
	}
	if pathLocation.MatchString(token) || networkPath(token) {
		return linkCandidate{}, false
	}
	return linkCandidate{end: len(token)}, true
}

func networkPath(token string) bool {
	if len(token) >= 2 && token[1] == ':' {
		token = token[2:]
	}
	return len(token) >= 2 && strings.ContainsRune(`/\`, rune(token[0])) && strings.ContainsRune(`/\`, rune(token[1]))
}

func (m *model) pendingLinks(row pendingRow, width int) (string, []linkSpan) {
	var cuts linkCuts
	if r := row.summary; r != nil {
		if m.screen.cells(row.text) > width {
			row.text, _ = m.rowHead(*r, &cuts)
		} else {
			cuts = r.cuts
		}
	}
	line := m.screen.expand(row.text)
	var spans []linkSpan
	for _, c := range linkCandidates(line, cuts...) {
		uri := line[c.start:c.end]
		if !c.web {
			uri = fileTarget(row.root, uri)
		}
		if uri != "" && len(uri) <= 1024 {
			spans = append(spans, linkSpan{c.start, c.end, ansi.SetHyperlink(uri)})
		}
	}
	return line, spans
}

func (m *model) wrapPending(width, room int) []string {
	row := m.out.pending[0]
	var line wrappedLine
	offset, consumed := 0, 1
	if row.tail == nil {
		line.text, line.spans = m.pendingLinks(row, width)
		line.budget = 4096
	} else {
		line = *row.tail
		offset, consumed = line.starts[0], len(line.starts)
	}
	m.out.pending = m.out.pending[consumed:]
	text := line.text[offset:]
	rows := m.screen.wrapExpanded(text, width, plainSpace)
	if len(rows) <= room && len(line.spans) == 0 {
		return rows
	}
	line.starts = m.screen.rowStarts(text, rows, offset)
	line.spans = budgetLinks(line.starts, line.spans, line.budget)
	n := min(room, len(rows))
	for i, part := range rows[:n] {
		rows[i] = line.next(part)
	}
	if n < len(rows) {
		line.width = width
		tail := new(line)
		rest := make([]pendingRow, 0, len(rows)-n+len(m.out.pending))
		for _, part := range rows[n:] {
			rest = append(rest, pendingRow{text: part, tail: tail})
		}
		m.out.pending = append(rest, m.out.pending...)
	}
	return rows[:n]
}

func (line *wrappedLine) next(text string) string {
	start := line.starts[0]
	line.starts = line.starts[1:]
	row, spans := annotateRow(text, start, line.spans)
	line.spans = spans
	line.budget -= len(row) - len(text)
	return row
}

func (s *screenState) rowStarts(line string, rows []string, offset int) []int {
	starts := make([]int, len(rows))
	pos := 0
	for i, row := range rows {
		pos = s.rowStart(line, pos, row)
		starts[i] = offset + pos
		pos += len(row)
	}
	return starts
}

func budgetLinks(starts []int, spans []linkSpan, remaining int) []linkSpan {
	row := 0
	for i, span := range spans {
		for row+1 < len(starts) && starts[row+1] <= span.start {
			row++
		}
		first := row
		for row+1 < len(starts) && starts[row+1] < span.end {
			row++
		}
		remaining -= (row - first + 1) * (len(span.open) + len(ansi.ResetHyperlink()))
		if remaining < 0 {
			return spans[:i]
		}
	}
	return spans
}

func annotateRow(row string, start int, spans []linkSpan) (string, []linkSpan) {
	var out strings.Builder
	pos := 0
	for len(spans) > 0 && spans[0].start < start+len(row) {
		span := spans[0]
		left, right := max(0, span.start-start), min(len(row), span.end-start)
		out.WriteString(row[pos:left])
		out.WriteString(span.open)
		out.WriteString(row[left:right])
		out.WriteString(ansi.ResetHyperlink())
		pos = right
		if span.end > start+len(row) {
			break
		}
		spans = spans[1:]
	}
	if pos == 0 {
		return row, spans
	}
	out.WriteString(row[pos:])
	return out.String(), spans
}
