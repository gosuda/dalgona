//go:build gui

package document

import (
	"context"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/input"
	"gioui.org/io/system"
	"gioui.org/unit"
)

const logicalWidth = 320

var scaleMatrix = []unit.Metric{
	{PxPerDp: 1, PxPerSp: 1},
	{PxPerDp: 1.25, PxPerSp: 1.25},
	{PxPerDp: 1.5, PxPerSp: 1.5},
	{PxPerDp: 2, PxPerSp: 2},
	{PxPerDp: 1, PxPerSp: 2},
	{PxPerDp: 2, PxPerSp: 4},
}

func shapeAt(d *Document, m unit.Metric) []*RowLayout {
	gtx := testContext(int(logicalWidth*m.PxPerDp), system.LTR)
	gtx.Metric = m
	shaper := testShaper()
	rows := make([]*RowLayout, d.Len())
	for b := range rows {
		rows[b] = ShapeRow(gtx, shaper, d.Block(b), 0, testTypography())
	}
	return rows
}

func TestMetricChangeReflowsWithoutMovingTheLogicalSelection(t *testing.T) {
	first := "The quick brown fox jumps over the lazy dog near the riverbank at dawn."
	second := "Second paragraph with 한국어 text and a tail that is long enough to wrap twice."
	doc := markdown(t, "scaled", first+"\n\n"+second)
	scope := NewScope("local", "thread-1")
	if _, err := scope.Put(doc); err != nil {
		t.Fatal(err)
	}
	ends := [2]int{len("The quick b"), len("Second parag")}
	sel := Selection{Anchor: doc.at(0, ends[0], After), Focus: doc.at(1, ends[1], After)}
	const copied = "rown fox jumps over the lazy dog near the riverbank at dawn.\n\nSecond parag"
	lines := map[unit.Metric][]int{}
	for _, m := range scaleMatrix {
		for b, r := range shapeAt(doc, m) {
			checkScaledRow(t, m, r, ends[b])
			lines[m] = append(lines[m], len(r.Lines))
		}
		var router input.Router
		if err := scope.CopyText(context.Background(), router.Source(), sel, &pages{}); err != nil {
			t.Fatal(err)
		}
		if got, ok := clipboardText(t, &router); !ok || got != copied {
			t.Fatalf("metric %+v copied %q, want %q", m, got, copied)
		}
	}
	checkScaledLines(t, lines)
}

func checkScaledLines(t *testing.T, lines map[unit.Metric][]int) {
	t.Helper()
	base := lines[scaleMatrix[0]]
	for _, m := range scaleMatrix {
		got := lines[m]
		if m.PxPerSp == m.PxPerDp && !slices.Equal(got, base) {
			t.Fatalf("display scale %v wraps into %v lines, want the %v lines of scale 1", m.PxPerDp, got, base)
		}
		if m.PxPerSp > m.PxPerDp && (got[0] <= base[0] || got[1] <= base[1]) {
			t.Fatalf("text scale %v on display scale %v wraps into %v lines, want more than %v", m.PxPerSp, m.PxPerDp, got, base)
		}
	}
}

func checkScaledRow(t *testing.T, m unit.Metric, r *RowLayout, end int) {
	t.Helper()
	text := r.Text
	if got := strings.Join(lineTexts(r.Flow), ""); got != text {
		t.Fatalf("metric %+v draws %q, want every byte of %q", m, got, text)
	}
	for _, line := range r.Lines {
		ink := strings.TrimRight(text[line.Text.Start:line.Text.End], " ")
		right, _, _ := r.Flow.Caret(line.Text.Start+len(ink), Before)
		if limit := logicalWidth * m.PxPerDp; right > limit {
			t.Fatalf("metric %+v line %q ends at %v px in %v px", m, ink, right, limit)
		}
	}
	x, top, bottom := r.Flow.Caret(end, After)
	if offset, _ := r.Flow.Hit(x+0.25, (top+bottom)/2); offset != end {
		t.Fatalf("metric %+v caret of byte %d at (%v,%v) hits byte %d in %q", m, end, x, top, offset, text)
	}
	if marks := r.Highlight(Span{Start: 0, End: end}); len(marks) == 0 {
		t.Fatalf("metric %+v draws no selection in %q", m, text)
	}
}
