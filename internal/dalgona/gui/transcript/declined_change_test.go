//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeclinedChangeShowsProposedPathsAndReasonWithoutDiff(t *testing.T) {
	change := func(d *daemon) []rpc.HistoryTurn {
		item := d.header("edit", rpc.KindFileChange, map[string]any{"status": rpc.StatusDeclined},
			fieldData{name: "changes", data: `[]`, json: true},
			fieldData{name: "arguments", data: `{"paths":["notes.md","next.md"]}`, json: true},
			fieldData{name: "aggregatedOutput", data: "declined by decider: outside scope"})
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted, item)}
	}
	withTranscript(t, change, func(t *testing.T, h *harness) {
		h.expect("Declined", "notes.md", "declined by decider: outside scope")
		h.click("Details")
		h.settle()
		h.expect("Declined", "notes.md", "next.md", "declined by decider: outside scope")
		if h.has("Changed") || h.has("Collapse file") {
			t.Fatal("declined proposal rendered as an applied change")
		}
	})
}
