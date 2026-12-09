//go:build gui

package transcript

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
)

func TestTurnRailHiddenForSingleTurnAndNavigatesMultipleTurns(t *testing.T) {
	withTranscript(t, assistantTurn("only one turn"), func(t *testing.T, h *harness) {
		assertNoTurnRailMarkers(t, h)
	})
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 320)
		h.frame()
		p := h.tr.panes[h.key]
		if !p.vp.Following() || p.vp.Offset() <= 0 {
			t.Fatalf("multi-turn transcript expected scrolled following state, got following=%v offset=%v", p.vp.Following(), p.vp.Offset())
		}
		checkTurnRailHoverAndJump(t, h, p)
	})
}

func assertNoTurnRailMarkers(t *testing.T, h *harness) {
	t.Helper()
	for _, label := range h.labels() {
		if len(label) >= 12 && label[:12] == "Jump to turn" {
			t.Fatalf("single-turn transcript rendered turn rail marker %q", label)
		}
	}
}

func checkTurnRailHoverAndJump(t *testing.T, h *harness, p *pane) {
	t.Helper()
	firstMarker := "Jump to turn 1: 1 · reply 0 second paragraph"
	btn, ok := h.button(firstMarker)
	if !ok {
		t.Fatalf("missing turn rail marker %q among %q", firstMarker, h.labels())
	}
	mid := f32.Pt(float32(btn.Desc.Bounds.Min.X+btn.Desc.Bounds.Max.X)/2, float32(btn.Desc.Bounds.Min.Y+btn.Desc.Bounds.Max.Y)/2)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: mid})
	h.frame()
	h.now = h.now.Add(chrome.TooltipDelay + time.Millisecond)
	h.frame()
	if !p.rail.markers[0].tip.Visible() {
		t.Fatal("hovering a turn rail marker did not display its preview tooltip after delay")
	}
	h.click(firstMarker)
	h.settle()
	if p.vp.Offset() > 1 {
		t.Fatalf("clicking turn 1 rail marker left viewport at offset %v, want top", p.vp.Offset())
	}
	if got := activeRailTurnID(p); got != "u0" {
		t.Fatalf("active rail turn = %q, want u0", got)
	}
}

func TestOverlayScrollbarDragsTranscriptViewport(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(800, 260)
		h.frame()
		p := h.tr.panes[h.key]
		before := p.vp.Offset()
		if before <= 0 {
			t.Fatalf("expected scrollable transcript offset > 0, got %v", before)
		}
		trackX := float32(h.size.X - 4)
		h.router.Queue(
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, float32(h.size.Y-20))},
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, 40)},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(trackX, 40)},
		)
		h.settle()
		if p.vp.Offset() >= before {
			t.Fatalf("dragging overlay scrollbar upward left offset %v >= %v", p.vp.Offset(), before)
		}
	})
}

func TestTurnRailHidesOnCompressedViewportAndCapsSampleLimit(t *testing.T) {
	turns := []railTurn{{id: "u0"}, {id: "u1"}, {id: "u2"}, {id: "u3"}}
	if got := sampleRailTurns(turns, 0); got != nil {
		t.Fatalf("sampleRailTurns(limit=0) = %v, want nil", got)
	}
	if got := sampleRailTurns(turns, 1); len(got) != 1 || got[0].id != "u0" {
		t.Fatalf("sampleRailTurns(limit=1) = %v, want 1 item", got)
	}
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 56)
		h.frame()
		assertNoTurnRailMarkers(t, h)
	})
}

func multiTurnWithCode(d *daemon) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{
		frozenTurn("u1", rpc.StatusCompleted,
			d.header("u1", rpc.KindUser, nil, fieldData{name: "text", data: "first prompt"}),
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "```go\nfmt.Println(\"ok\")\n```\n\n" + longFillerParagraphs(14)}),
		),
		frozenTurn("u2", rpc.StatusCompleted,
			d.header("u2", rpc.KindUser, nil, fieldData{name: "text", data: "second prompt"}),
			d.header("a2", rpc.KindAgent, nil, fieldData{name: "text", data: "final reply"}),
		),
	}
}

func longFillerParagraphs(n int) string {
	out := ""
	for range n {
		out += "Transcript filler paragraph for scrolling and scrollbar verification.\n\n"
	}
	return out
}
