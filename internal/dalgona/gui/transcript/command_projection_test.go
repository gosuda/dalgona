//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestCommandHeaderExposesOverrideWithoutChangingCopiedSource(t *testing.T) {
	const command = "printf 'safe\u202eabc'"
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted,
			d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted},
				fieldData{name: "command", data: command}, fieldData{name: "aggregatedOutput", data: "output"}))}
	}, func(t *testing.T, h *harness) {
		h.expect("$ printf 'safe<U+202E>abc'")
		h.click("Details")
		h.settle()
		h.click("Open full text")
		h.frame()
		h.click("Copy all")
		waitReviewWork(h)
		if _, data, ok := h.router.WriteClipboard(); !ok || string(data) != command+"\n\noutput" {
			t.Fatalf("copied command and output = %q", data)
		}
	})
}
