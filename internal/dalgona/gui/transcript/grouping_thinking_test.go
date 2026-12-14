//go:build gui

package transcript

import (
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestNamespacedAliasesCountByConsequence(t *testing.T) {
	for name, want := range map[string]string{"fs__LIST_FILES": "Explored 1 step", "fs/REWRITE": "Edited 1 file", "fs:Replace": "Edited 1 file", "shell.Command_Exec": "Ran 1 command"} {
		e := Entry{Kind: KindTool}
		e.Facts.tool = name
		if got := groupSummary([]Entry{e}, func(Entry) int { return 1 }); got != want {
			t.Errorf("%s counted as %q, want %q", name, got, want)
		}
	}
}

func TestDeclinedCommandBreaksLowGroup(t *testing.T) {
	entries := entriesOf(t, state.TurnView{ID: "u1", Items: []state.ItemView{itemOf(t, "u1", "run", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}), itemOf(t, "u1", "declined", rpc.KindCommand, map[string]any{"status": rpc.StatusDeclined})}})
	got := groupTools(entries)
	if len(got) != 2 || got[1].Kind != KindCommand {
		t.Fatalf("declined command folded into %d rows", len(got))
	}
}

func TestConsequenceGroupingOrdersEditRunToolExploreAndBreaksOnFailure(t *testing.T) {
	done := func(tool string) map[string]any {
		return map[string]any{"tool": tool, "status": rpc.StatusCompleted}
	}
	turn := state.TurnView{ID: "u1", Items: []state.ItemView{
		itemOf(t, "u1", "r1", rpc.KindMCP, done("read_file")),
		itemOf(t, "u1", "g1", rpc.KindMCP, done("grep_search")),
		itemOf(t, "u1", "f1", rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}),
		itemOf(t, "u1", "fail", rpc.KindCommand, map[string]any{"status": rpc.StatusFailed}),
		itemOf(t, "u1", "r2", rpc.KindMCP, done("fs.list_dir")),
		itemOf(t, "u1", "c1", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}),
		itemOf(t, "u1", "m1", rpc.KindMCP, done("custom_sync")),
		itemOf(t, "u1", "a1", rpc.KindAgent, nil),
		itemOf(t, "u1", "solo", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}),
	}}
	entries := entriesOf(t, turn)
	grouped := groupRoutineTools(entries, func(e Entry) bool {
		return toolKind(e.Kind) && e.Facts.status == rpc.StatusCompleted && !e.Failed() && !e.Live()
	})
	var got []string
	for _, e := range grouped {
		if e.Kind == KindGroup {
			got = append(got, groupSummary(e.Members, func(Entry) int { return 2 }))
			continue
		}
		got = append(got, e.Item.Key.Item)
	}
	want := []string{
		"Edited 2 files · explored 2 steps",
		"fail",
		"Ran 1 command · called 1 tool · explored 1 step",
		"a1",
		"solo",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("routine grouping = %q, want %q", got, want)
	}
	if groupConsequence(grouped[0].Members) != consequenceEdit {
		t.Fatalf("first group consequence = %d, want edit", groupConsequence(grouped[0].Members))
	}
	if groupConsequence(grouped[2].Members) != consequenceRun {
		t.Fatalf("second group consequence = %d, want run", groupConsequence(grouped[2].Members))
	}
}

func TestRoutineToolGroupExpandsAndCollapsesInlineInMediumVerbosity(t *testing.T) {
	routineTurn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("u", rpc.KindUser, nil, fieldData{name: "text", data: "check files"}),
			d.header("t1", rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusCompleted, "durationMs": 120},
				fieldData{name: "result", data: "package main"}),
			d.header("t2", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 300},
				fieldData{name: "command", data: "go test ./..."}, fieldData{name: "aggregatedOutput", data: "ok demo"}),
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "All green."}),
		)}
	}
	withTranscript(t, routineTurn, func(t *testing.T, h *harness) {
		summary := "Ran 1 command · explored 1 step"
		h.expect(summary, "420 ms", "All green.")
		if h.has("$ go test ./...") {
			t.Fatal("collapsed routine group exposed member command before expand")
		}
		h.click(summary)
		h.settle()
		h.expect(summary, "$ go test ./...", "ok demo", "package main")
		h.click(summary)
		h.settle()
		if h.has("$ go test ./...") {
			t.Fatal("collapsing routine group left member command visible")
		}
		h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(1, 1)})
		h.now = h.now.Add(theme.MotionQuick + 10*time.Millisecond)
		h.frame()
		_, _ = h.router.WakeupTime()
		h.frame()
		if at, ok := h.router.WakeupTime(); ok {
			t.Fatalf("settled tool group scheduled idle wakeup at %v", at)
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
