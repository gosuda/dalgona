//go:build gui

package transcript

import (
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestToolDetailsToggleOnlyOneCallAndSettle(t *testing.T) {
	turn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted,
			d.header("first", rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusCompleted, "durationMs": 120},
				fieldData{name: "result", data: `{"content":[{"text":"package main"}]}`, json: true}),
			d.header("second", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 300},
				fieldData{name: "command", data: "go test ./..."}, fieldData{name: "aggregatedOutput", data: "ok demo"}),
		)}
	}
	withTranscript(t, turn, func(t *testing.T, h *harness) {
		h.expect("120 ms", "300 ms", "$ go test ./...", "Details")
		if h.has("package main") || h.has("ok demo") {
			t.Fatal("adjacent calls disclosed output before an explicit action")
		}
		h.click("Details")
		h.settle()
		if h.has("package main") == h.has("ok demo") {
			t.Fatal("Details must expand exactly one call")
		}
		h.click("Details")
		h.settle()
		if h.has("package main") || h.has("ok demo") {
			t.Fatal("closing Details left output visible")
		}
		h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
		h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
		h.frame()
		_, _ = h.router.WakeupTime()
		h.frame()
		if at, ok := h.router.WakeupTime(); ok {
			t.Fatalf("settled calls scheduled idle wakeup at %v", at)
		}
	})
}

func TestThinkingBlockShowsTabularDurationAndExpandsInlineInMediumVerbosity(t *testing.T) {
	thinkingTurn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("u", rpc.KindUser, nil, fieldData{name: "text", data: "why?"}),
			d.header("r1", rpc.KindReasoning, map[string]any{"durationMs": 2400},
				fieldData{name: "content", data: "step one reasoning\nstep two reasoning\nstep three reasoning"}),
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "Because it works."}),
		)}
	}
	withTranscript(t, thinkingTurn, func(t *testing.T, h *harness) {
		h.expect("Thinking", "3 lines", "2s", "Open full text", "Because it works.")
		if h.has("step one reasoning") {
			t.Fatal("collapsed thinking block showed body before expand")
		}
		h.click("Thinking")
		h.settle()
		h.expect("Thinking", "step one reasoning", "step two reasoning", "step three reasoning")
		h.click("Thinking")
		h.settle()
		if h.has("step one reasoning") {
			t.Fatal("collapsing thinking block left reasoning body visible")
		}
		h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
		h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
		h.frame()
		_, _ = h.router.WakeupTime()
		h.frame()
		if at, ok := h.router.WakeupTime(); ok {
			t.Fatalf("settled thinking block scheduled idle wakeup at %v", at)
		}
	})
}
