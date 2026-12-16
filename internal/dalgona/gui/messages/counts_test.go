package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestCountsNameTheAffectedContent(t *testing.T) {
	for _, row := range []struct {
		n                            int
		paste, next, folded, omitted string
	}{
		{0, "Pasted text · 0 lines", "Find next (0 matches)", "… 0 more lines folded", "… 0 more lines"},
		{1, "Pasted text · 1 line", "Find next (1 match)", "… 1 more line folded", "… 1 more line"},
		{12, "Pasted text · 12 lines", "Find next (12 matches)", "… 12 more lines folded", "… 12 more lines"},
	} {
		got := [4]string{messages.PastedText(row.n), messages.FindNext(row.n), messages.FoldedLines(row.n), messages.MoreLines(row.n)}
		if want := [4]string{row.paste, row.next, row.folded, row.omitted}; got != want {
			t.Errorf("count %d: got %q, want %q", row.n, got, want)
		}
	}
}
