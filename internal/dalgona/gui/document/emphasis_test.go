package document

import "testing"

func TestAdjacentEmphasis(t *testing.T) {
	t.Parallel()
	for mark, style := range map[string]Style{"*": Emphasis, "**": Strong} {
		for _, pair := range [][2]string{{"한글", "는"}, {"한글", ":"}, {"〈인용〉", "가"}, {"word", "s"}, {"word", ":"}, {"(quote)", "s"}} {
			source := mark + pair[0] + mark + pair[1]
			p := parseMarkdown(source, 0, len(source), nil).blocks[0].Projection
			if p.Text != pair[0]+pair[1] || p.Runs[0].Style != style || p.Runs[0].Text.End != len(pair[0]) {
				t.Errorf("%q projected as %+v", source, p)
			}
		}
	}
}
