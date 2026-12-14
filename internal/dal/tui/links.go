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
	wrapped    bool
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
	if root == "" || strings.HasPrefix(path, "//") {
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

var (
	pathLocation = regexp.MustCompile(`:[0-9]+$`)
	linkToken    = regexp.MustCompile(`(?:^|[\s\p{Z}"'\x60<]|\x1b\[[0-9;:]*m)((?:https?://|\.{0,2}/)[^\s\p{Z}\p{C}"'\x60<>]*)`)
)

func findLinks(line, root string) []linkSpan {
	if !strings.Contains(line, "/") {
		return nil
	}
	var spans []linkSpan
	for _, match := range linkToken.FindAllStringSubmatchIndex(line, -1) {
		start := match[2]
		token := line[start:match[3]]
		var uri string
		if strings.HasPrefix(token, "http") {
			token = strings.TrimRight(token, ".,;:!?")
			u, err := url.Parse(token)
			if err != nil || u.Hostname() == "" {
				continue
			}
			uri = token
		} else if !pathLocation.MatchString(token) {
			uri = fileTarget(root, token)
		}
		if uri != "" && len(uri) <= 1024 {
			spans = append(spans, linkSpan{start, start + len(token), ansi.SetHyperlink(uri)})
		}
	}
	return spans
}

func (s *screenState) printRows(row pendingRow, width int) []string {
	if row.wrapped {
		return []string{row.text}
	}
	line := s.expand(row.text)
	rows := s.wrap(line, width)
	return s.linkRows(line, rows, findLinks(line, row.root))
}

func (s *screenState) linkRows(line string, rows []string, spans []linkSpan) []string {
	if len(spans) == 0 {
		return rows
	}
	starts := make([]int, len(rows))
	pos := 0
	for i, row := range rows {
		starts[i] = s.rowStart(line, pos, row)
		pos = starts[i] + len(row)
	}
	spans = budgetLinks(starts, spans)
	for i, row := range rows {
		if len(spans) == 0 {
			break
		}
		rows[i], spans = annotateRow(row, starts[i], spans)
	}
	return rows
}

func budgetLinks(starts []int, spans []linkSpan) []linkSpan {
	row, remaining := 0, 4096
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
