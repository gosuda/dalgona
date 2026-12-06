//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTurnReviewShowsOnlyAfterTheLastRowOfTheOpenTurn(t *testing.T) {
	turns := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{
			frozenTurn("u1", rpc.StatusCompleted, d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "older reply"})),
			frozenTurn("u2", rpc.StatusCompleted,
				d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "latest first reply"}),
				d.header("a2", rpc.KindAgent, nil, fieldData{name: "text", data: "latest last reply"})),
		}
	}
	withTranscript(t, turns, func(t *testing.T, h *harness) {
		h.expect("older reply", "latest last reply")
		judged := func(turn, summary string) {
			h.d.event("t1", "dalgona/turn/judged", map[string]any{"threadId": "t1", "turnId": turn, "verdict": "flagged", "summary": summary, "paths": []string{"a.go"}, "by": "judge"})
		}
		judged("u1", "Older turn verdict")
		judged("u2", "Latest turn verdict")
		h.settle()
		if h.has("Older turn verdict") {
			t.Fatal("a closed turn shows a live turn review")
		}
		if shown := labelCount(h, "Latest turn verdict"); shown != 1 {
			t.Fatalf("the open turn shows its review %d times, want 1", shown)
		}
		assertPaneOrder(t, h, []string{"u1/a1", "u2/a1", "u2/a2", "u2/" + itemReview})
	})
}

func labelCount(h *harness, label string) int {
	shown := 0
	for _, l := range h.labels() {
		if l == label {
			shown++
		}
	}
	return shown
}

func assertPaneOrder(t *testing.T, h *harness, want []string) {
	t.Helper()
	order := h.tr.panes[h.key].order
	if len(order) != len(want) {
		t.Fatalf("the pane holds %d rows, want %d", len(order), len(want))
	}
	for i, r := range order {
		if got := r.id.Turn + "/" + r.id.Item; got != want[i] {
			t.Fatalf("row %d is %s, want %s", i, got, want[i])
		}
	}
}
