//go:build gui

package platform

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	unitsFamily = "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	unitsFlag   = "\U0001F1F0\U0001F1F7"
	unitsText   = "a\u00E9\uD55C" + unitsFamily + unitsFlag + "e\u0301"
)

func wantGioSelection(t *testing.T, rig *editorRig, start, end int) {
	t.Helper()
	if s, e := rig.editor.widget.Selection(); s != start || e != end {
		t.Fatalf("Selection() = %d, %d; want rune offsets %d, %d", s, e, start, end)
	}
}

func TestGioEditorUnitsMatchTheDocumentedTable(t *testing.T) {
	rig := newEditorRig(t, prompt(100), textinput.Draft{Text: unitsText, Selection: caretAt(0)})
	w := &rig.editor.widget
	if len(unitsText) != 35 || w.Len() != 12 {
		t.Fatalf("the text has %d bytes and Len() = %d; want 35 bytes and 12 runes", len(unitsText), w.Len())
	}
	w.SetCaret(12, 3)
	wantGioSelection(t, rig, 12, 3)
	if got := w.SelectionLen(); got != 9 {
		t.Fatalf("SelectionLen() = %d, want 9 runes", got)
	}
	w.SetCaret(3, 12)
	wantGioSelection(t, rig, 3, 12)

	rune0End := wantGioRegionsAdjacent(t, rig)
	if empty := w.Regions(1, 1, nil); len(empty) != 1 || empty[0].Bounds.Dx() != 0 || empty[0].Bounds.Min.X != rune0End {
		t.Fatalf("Regions(1, 1) = %v, want one region of no width at the end of rune 0, x = %d", empty, rune0End)
	}

	w.SetCaret(3, 3)
	w.MoveCaret(1, 1)
	wantGioSelection(t, rig, 8, 8)
	w.MoveCaret(-1, 0)
	wantGioSelection(t, rig, 3, 8)
	w.MoveCaret(0, 1)
	wantGioSelection(t, rig, 3, 10)
	w.MoveCaret(0, 1)
	wantGioSelection(t, rig, 3, 12)

	wantGioDeletesAroundCaret(t, rig)
	wantGioDeletesSelectionThenInserts(t, rig)
}

func wantGioRegionsAdjacent(t *testing.T, rig *editorRig) int {
	t.Helper()
	w := &rig.editor.widget
	first, second, both := w.Regions(0, 1, nil), w.Regions(1, 2, nil), w.Regions(0, 2, nil)
	if len(first) != 1 || len(second) != 1 || len(both) != 1 {
		t.Fatalf("Regions gave %d, %d, and %d regions; want one each on the first line", len(first), len(second), len(both))
	}
	a, e, ae := first[0].Bounds, second[0].Bounds, both[0].Bounds
	if a.Dx() <= 0 || e.Dx() <= 0 || a.Max.X != e.Min.X || ae.Min.X != a.Min.X || ae.Max.X != e.Max.X {
		t.Fatalf("Regions(0, 1) = %v, Regions(1, 2) = %v, Regions(0, 2) = %v; want adjacent half-open rune ranges", a, e, ae)
	}
	return a.Max.X
}

func wantGioDeletesAroundCaret(t *testing.T, rig *editorRig) {
	t.Helper()
	w := &rig.editor.widget
	w.SetCaret(3, 3)
	if got := w.Delete(1); got != 5 || w.Text() != "a\u00E9\uD55C"+unitsFlag+"e\u0301" {
		t.Fatalf("Delete(1) before the family emoji removed %d runes and left %q; want 5 runes removed", got, w.Text())
	}
	if got := w.Delete(-1); got != -1 || w.Text() != "a\u00E9"+unitsFlag+"e\u0301" {
		t.Fatalf("Delete(-1) returned %d and left %q; want -1 for the one-rune syllable removed backward", got, w.Text())
	}
}

func wantGioDeletesSelectionThenInserts(t *testing.T, rig *editorRig) {
	t.Helper()
	w := &rig.editor.widget
	w.SetCaret(0, 2)
	if got := w.Delete(2); got != 4 || w.Text() != "e\u0301" {
		t.Fatalf("Delete(2) over a two-rune selection removed %d runes and left %q; want the selection and one cluster, 4 runes", got, w.Text())
	}
	if got := w.Delete(1); got != 2 || w.Len() != 0 {
		t.Fatalf("Delete(1) removed %d runes and left %d; want the two-rune cluster removed", got, w.Len())
	}
	if got := w.Insert("\uD55C" + unitsFamily); got != 6 || w.Len() != 6 {
		t.Fatalf("Insert returned %d and Len() = %d; want 6 runes", got, w.Len())
	}
	wantGioSelection(t, rig, 6, 6)
}
