package tui

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
)

func (item *listItem) matchPath(query, suffix string) {
	path := strings.TrimSuffix(item.label, suffix)
	base := filepath.Base(path)
	item.match = ranker.FileMatch(strings.TrimSuffix(query, suffix), base, path)
	if item.match.Field == 0 {
		item.matchOffset = utf8.RuneCountInString(strings.TrimSuffix(strings.TrimSuffix(path, "/"), base))
	}
	item.match.Field = 0
}

func (t theme) popupText(item listItem, selected bool) string {
	var out strings.Builder
	for part, matched := range item.match.Runs(0, item.label, item.matchOffset) {
		switch {
		case matched:
			out.WriteString(t.mark(part))
		case selected:
			out.WriteString(t.paintBold(roleText, part))
		default:
			out.WriteString(t.paint(roleText, part))
		}
	}
	return out.String()
}

func (t theme) popupDetail(item listItem, separator string) string {
	prefix := ""
	if item.lead != "" {
		prefix = item.lead + separator
	}
	var out strings.Builder
	for part, matched := range item.match.Runs(1, prefix+item.detail, utf8.RuneCountInString(prefix)) {
		if matched {
			out.WriteString(t.mark(part))
		} else {
			out.WriteString(t.paint(roleDim, part))
		}
	}
	return out.String()
}
