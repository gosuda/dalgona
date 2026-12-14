package textinput

import (
	"strings"
	"unicode/utf8"
)

func ApprovalText(source string) string {
	var out strings.Builder
	start := 0
	for i, r := range source {
		if r == '\n' || r == '\t' {
			continue
		}
		if !isControl(r) && !IsLineBreak(r) && !strings.HasPrefix(source[i:], "<U+") && lookup(r).property&defaultIgnorable == 0 {
			continue
		}
		out.WriteString(source[start:i])
		out.WriteString(Visible(r))
		start = i + utf8.RuneLen(r)
	}
	if start == 0 {
		return source
	}
	out.WriteString(source[start:])
	return out.String()
}
