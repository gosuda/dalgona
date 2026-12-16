package tui

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var promptSGR = regexp.MustCompile(`^\x1b\[([0-9;]*)m`)

func boldAfterSGR(bold bool, params string) bool {
	for code := range strings.SplitSeq(params, ";") {
		switch code {
		case "", "0", "22":
			bold = false
		case "1":
			bold = true
		}
	}
	return bold
}

func plainRunes(line string) string {
	var out strings.Builder
	bold := false
	for line != "" {
		if match := promptSGR.FindStringSubmatch(line); match != nil {
			bold = boldAfterSGR(bold, match[1])
			line = line[len(match[0]):]
			continue
		}
		r, size := utf8.DecodeRuneInString(line)
		if !bold && r != ' ' {
			out.WriteRune(r)
		}
		line = line[size:]
	}
	return out.String()
}

func TestPromptRowPutsTextBesideTheMarkInBold(t *testing.T) {
	t.Parallel()
	for _, color := range []bool{false, true} {
		m := newTestModel(nil, Options{})
		m.screen.theme = newTheme(themeNight, color)
		m.screen.width = 20
		lines := m.renderItem(rpc.Item{
			Type:     "userMessage",
			Text:     "ultrathink alpha beta gamma\nnext",
			Keywords: []rpc.KeywordMatch{{ByteRange: rpc.ByteRange{Start: 0, End: 10}}},
		}, verbosityMedium)
		want := []string{"› ultrathink alpha", "  beta gamma", "  next", ""}
		got := make([]string, len(lines))
		for i, line := range lines {
			got[i] = ansi.Strip(line)
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("color=%v prompt rows = %q, want %q", color, got, want)
		}
		for i, line := range lines {
			if loose := plainRunes(line); loose != "" {
				t.Fatalf("color=%v row %d %q has non-bold cells %q", color, i, line, loose)
			}
		}
	}
}
