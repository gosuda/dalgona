//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestToolDetailsAndFullTextKeepEveryResultLine(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted,
			d.header("tool", rpc.KindDynamic, map[string]any{"status": rpc.StatusCompleted, "tool": "lookup"},
				fieldData{name: "contentItems", data: `[{"type":"inputText","text":"one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"}]`, json: true}))}
	}, func(t *testing.T, h *harness) {
		h.expect("lookup", "Done", "Details")
		if h.has("one") || h.has("ten") {
			t.Fatal("closed tool exposed result lines")
		}
		h.click("Details")
		h.settle()
		h.expect("one", "two", "three", "four", "ten")
		h.click("Open full text")
		h.settleUntil("ten")
		h.expect("one", "four", "ten")
	})
}
