//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPendingAndFinishedCommandsKeepTheirOwnStatus(t *testing.T) {
	for _, status := range []string{"inProgress", "awaitingApproval"} {
		t.Run(status, func(t *testing.T) {
			withTranscriptAt(t, "low", func(d *daemon) []rpc.HistoryTurn {
				return []rpc.HistoryTurn{frozenTurn("turn", "inProgress",
					d.header("done", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: "command", data: "pwd"}),
					d.header("pending", rpc.KindCommand, map[string]any{"status": status}, fieldData{name: "command", data: "make check"}))}
			}, func(t *testing.T, h *harness) {
				h.expect("$ pwd", "Done", "$ make check", stateWord(status))
			})
		})
	}
}
