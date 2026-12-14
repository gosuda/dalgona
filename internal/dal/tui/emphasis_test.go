package tui

import (
	"strings"
	"testing"
)

func TestAdjacentEmphasis(t *testing.T) {
	t.Parallel()
	for _, color := range []bool{false, true} {
		key := mdKey{width: 100, theme: newTheme(themeNight, color)}
		for _, mark := range []string{"*", "**"} {
			for _, pair := range [][2]string{{"한글", "는"}, {"한글", ":"}, {"〈인용〉", "가"}, {"word", "s"}, {"word", ":"}, {"(quote)", "s"}} {
				source := mark + pair[0] + mark + pair[1]
				if got := strings.TrimSpace(stripANSI(key.render(source))); got != pair[0]+pair[1] {
					t.Errorf("color=%t %q rendered as %q", color, source, got)
				}
			}
		}
	}
}
