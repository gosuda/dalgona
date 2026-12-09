//go:build gui

package transcript

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestUserPromptCardFoldsLongPromptAndPreservesFullCopyAndKeywords(t *testing.T) {
	lines := []string{
		"deploy step one with alpha",
		"line two context",
		"line three context",
		"line four context",
		"line five context",
		"line six context",
		"line seven hidden until expanded",
		"line eight hidden until expanded",
		"line nine hidden with 한글 text",
		"line ten final marker",
	}
	full := strings.Join(lines, "\n")
	turn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("u1", rpc.KindUser, map[string]any{
				"keywords": []map[string]any{
					{"word": "deploy", "byteRange": map[string]int{"start": 0, "end": 6}},
				},
			}, fieldData{name: "text", data: full}),
		)}
	}
	withTranscript(t, turn, func(t *testing.T, h *harness) {
		h.expect("You", "deploy step one with alpha", "Keywords: deploy", "Show more", "… 4 more lines")
		if h.has("line ten final marker") {
			t.Fatal("long user prompt showed line ten before Show more")
		}
		h.click("Copy message")
		assertActionClipboard(t, h, full)
		h.click("Show more")
		h.settle()
		h.expect("line ten final marker", "Show less")
		h.click("Show less")
		h.settle()
		if h.has("line ten final marker") {
			t.Fatal("Show less left line ten visible")
		}
	})
	longUTF8 := strings.Repeat("가", 200)
	preview, folded := foldUserText(longUTF8)
	if !folded || !utf8.ValidString(preview) || len(preview) > userFoldBytes {
		t.Fatalf("foldUserText split UTF-8: folded=%v valid=%v len=%d", folded, utf8.ValidString(preview), len(preview))
	}
}

func TestHoverRevealTurnActionsRevealOnHoverAndFocusAndRouteForkAndRewind(t *testing.T) {
	turn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("u1", rpc.KindUser, nil, fieldData{name: "text", data: "ship it"}),
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "Ready to ship."}),
		)}
	}
	withTranscript(t, turn, func(t *testing.T, h *harness) {
		if h.has("Document actions") {
			t.Fatal("legacy Document actions pill still appears")
		}
		assistant := h.tr.panes[h.key].rows[identity(h.key, "u1", "a1")]
		checkAssistantHoverAndFocus(t, h, assistant)
		checkTurnRouteActions(t, h)
		checkTurnCopyTimerIdle(t, h, assistant)
	})
}

func checkAssistantHoverAndFocus(t *testing.T, h *harness, assistant *row) {
	t.Helper()
	if assistant.hovered || assistant.turnAct.copiedActive(h.now) {
		t.Fatal("assistant actions reported active before hover or focus")
	}
	headerY := labelOrigin(t, h, "dalgona").Y
	copyBtn, ok := h.button("Copy Markdown")
	if !ok || copyBtn.Desc.Bounds.Min.Y > headerY+20 {
		t.Fatalf("assistant Copy Markdown (%v) is not in the message header (Y=%d)", copyBtn.Desc.Bounds, headerY)
	}
	pt := h.textPoint("Ready to ship.")
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt})
	h.frame()
	if !assistant.hovered {
		t.Fatal("hovering the assistant message did not set hovered state")
	}
	h.router.Queue(pointer.Event{Kind: pointer.Cancel, Source: pointer.Mouse})
	h.frame()
	if assistant.hovered {
		t.Fatal("pointer.Cancel left assistant message hovered")
	}
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt})
	h.frame()
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
	h.frame()
	if assistant.hovered {
		t.Fatal("moving pointer away left assistant message hovered")
	}
	h.router.Source().Execute(key.FocusCmd{Tag: &assistant.turnAct.fork})
	h.frame()
	if !h.router.Source().Focused(&assistant.turnAct.fork) {
		t.Fatal("Fork turn action did not take keyboard focus")
	}
}

func checkTurnRouteActions(t *testing.T, h *harness) {
	t.Helper()
	h.click("Fork")
	h.click("Rewind to here")
	want := []shell.Route{
		{Panel: "fork", Thread: h.key, Turn: "u1"},
		{Panel: "revert", Thread: h.key, Turn: "u1"},
	}
	if len(h.routes) != 2 || h.routes[0] != want[0] || h.routes[1] != want[1] {
		t.Fatalf("routes = %+v, want %+v", h.routes, want)
	}
}

func checkTurnCopyTimerIdle(t *testing.T, h *harness, assistant *row) {
	t.Helper()
	h.click("Copy Markdown")
	assertActionClipboard(t, h, "Ready to ship.")
	if !assistant.turnAct.copiedActive(h.now) {
		t.Fatal("Copy Markdown did not activate Copied state")
	}
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
	h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
	h.frame()
	_, _ = h.router.WakeupTime()
	h.frame()
	at, ok := h.router.WakeupTime()
	if !ok || !at.Equal(assistant.turnAct.copiedUntil) {
		t.Fatalf("Copy Markdown wakeup = (%v, %v), want %v", at, ok, assistant.turnAct.copiedUntil)
	}
	h.now = assistant.turnAct.copiedUntil.Add(time.Millisecond)
	h.frame()
	_, _ = h.router.WakeupTime()
	h.frame()
	if assistant.turnAct.copiedActive(h.now) {
		t.Fatal("Copied state stayed active past 1.5s")
	}
	if at, ok := h.router.WakeupTime(); ok {
		t.Fatalf("idle frame scheduled wakeup at %v after Copied reverted", at)
	}
}
