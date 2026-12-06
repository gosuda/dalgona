//go:build gui

package transcript

import (
	"image"
	"testing"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	scaledParagraph = "All done with a sentence that is long enough to wrap at three hundred and twenty logical pixels of width."
	scaledCopy      = "build it\n\nPlan\n\n" + scaledParagraph
)

var scaleMatrix = []unit.Metric{
	{PxPerDp: 1.25, PxPerSp: 1.25},
	{PxPerDp: 1.5, PxPerSp: 1.5},
	{PxPerDp: 2, PxPerSp: 2},
	{PxPerDp: 1, PxPerSp: 2},
	{PxPerDp: 2, PxPerSp: 4},
	{PxPerDp: 1, PxPerSp: 1},
}

func scaledTurn(d *daemon) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
		d.header("i1", rpc.KindUser, nil, fieldData{name: "text", data: "build it"}),
		d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: "# Plan\n\nAll **done** with a sentence that is long enough to wrap at three hundred and twenty logical pixels of width."}),
	)}
}

func (h *harness) scale(m unit.Metric) {
	h.metric = m
	h.size = image.Pt(int(320*m.PxPerDp), int(600*m.PxPerDp))
	h.settle()
}

func (h *harness) paragraphHeight(label string) int {
	h.t.Helper()
	for _, n := range h.nodes {
		if n.Desc.Label == label && !n.Desc.Bounds.Empty() {
			return n.Desc.Bounds.Dy()
		}
	}
	h.t.Fatalf("no drawn label %q among %q", label, h.labels())
	return 0
}

func TestMetricChangeReflowsTheTranscriptAndKeepsTheSelection(t *testing.T) {
	withTranscript(t, scaledTurn, func(t *testing.T, h *harness) {
		h.scale(unit.Metric{PxPerDp: 1, PxPerSp: 1})
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress("A", key.ModShortcut)
		p := h.tr.panes[h.key]
		held := p.sel.Selection
		if !p.sel.Selected || held.Collapsed() {
			t.Fatal("select all selected nothing")
		}
		base := h.paragraphHeight(scaledParagraph)
		for _, m := range scaleMatrix {
			h.scale(m)
			if !p.sel.Selected || p.sel.Selection != held {
				t.Fatalf("metric %+v changed the selection from %+v to %+v", m, held, p.sel.Selection)
			}
			h.keyPress("C", key.ModShortcut)
			h.settle()
			if mime, content, ok := h.router.WriteClipboard(); !ok || mime != "application/text" || string(content) != scaledCopy {
				t.Fatalf("metric %+v copied %q (%v), want %q; notice %q", m, content, ok, scaledCopy, h.tr.notice)
			}
			checkScaledGeometry(t, h, m, base)
		}
	})
}

func checkScaledGeometry(t *testing.T, h *harness, m unit.Metric, base int) {
	t.Helper()
	for _, n := range h.nodes {
		if b := n.Desc.Bounds; scaledDrawn(n) && (b.Min.X < 0 || b.Max.X > h.size.X) {
			t.Fatalf("metric %+v draws %q at %v outside the %d px width", m, n.Desc.Label, b, h.size.X)
		}
	}
	checkScaledHeight(t, m, float32(h.paragraphHeight(scaledParagraph))/m.PxPerDp, float32(base))
	if p := h.tr.panes[h.key]; !p.vp.Following() {
		t.Fatalf("metric %+v stopped following the end", m)
	}
}

func checkScaledHeight(t *testing.T, m unit.Metric, logical, base float32) {
	t.Helper()
	if m.PxPerSp == m.PxPerDp && (logical < base-2 || logical > base+2) {
		t.Fatalf("display scale %v draws the paragraph %v dp high, want the %v dp of scale 1", m.PxPerDp, logical, base)
	}
	if m.PxPerSp > m.PxPerDp && logical < 2*base {
		t.Fatalf("text scale %v on display scale %v draws the paragraph %v dp high, want at least twice %v dp", m.PxPerSp, m.PxPerDp, logical, base)
	}
}

func scaledDrawn(n input.SemanticNode) bool {
	d := n.Desc
	named := d.Label == scaledParagraph || d.Label == "build it" || d.Label == "Plan"
	return !d.Bounds.Empty() && (d.Class == semantic.Button || named)
}
