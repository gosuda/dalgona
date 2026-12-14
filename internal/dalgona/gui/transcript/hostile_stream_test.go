//go:build gui

package transcript

import (
	"slices"
	"strings"
	"testing"

	"gioui.org/io/semantic"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestHostileStreamRepeatedStartCannotEraseStoppedOutcome(t *testing.T) {
	withTranscript(t, func(*daemon) []rpc.HistoryTurn { return nil }, func(t *testing.T, h *harness) {
		start := map[string]any{"turn": map[string]string{"id": "u", "status": "inProgress"}}
		h.d.event("t1", "turn/started", start)
		h.d.event("t1", "turn/completed", map[string]any{"turn": map[string]string{"id": "u", "status": "interrupted"}})
		h.settle()
		h.expect(outcomeStopped)
		h.d.event("t1", "turn/started", start)
		h.settle()
		h.expect(outcomeStopped)
	})
}

func TestHostileStreamDuplicateItemCannotReplaceUnknownTypeOrState(t *testing.T) {
	status := "pending\u2067עברית العربية\u2069" + strings.Repeat("界", 512) + "end"
	withTranscript(t, func(*daemon) []rpc.HistoryTurn { return nil }, func(t *testing.T, h *harness) {
		h.d.event("t1", "turn/started", map[string]any{"turn": map[string]string{"id": "u", "status": "inProgress"}})
		item := h.d.header("shared", "futureSearch", map[string]any{"status": status})
		note := map[string]any{"turnId": "u", "item": item}
		h.d.event("t1", "item/started", note)
		h.d.event("t1", "item/completed", note)
		h.settle()
		h.expect("Future search", status)
		h.d.event("t1", "item/started", map[string]any{"turnId": "u", "item": h.d.header("shared", "otherSearch", nil)})
		h.settle()
		h.expect("Future search", status)
		if h.has("Other search") {
			t.Fatal("duplicate start created another row")
		}
	})
}

func TestHostileStreamReconnectReplacesPartialTextWithOrderedHistory(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("before", rpc.StatusCompleted, d.header("same", rpc.KindAgent, nil, fieldData{name: "text", data: "earlier answer"}))}
	}, func(t *testing.T, h *harness) {
		d := h.d
		d.event("t1", "turn/started", map[string]any{"turn": map[string]string{"id": "during", "status": "inProgress"}})
		d.event("t1", "item/started", map[string]any{"turnId": "during", "item": d.header("same", rpc.KindAgent, nil)})
		d.event("t1", "item/agentMessage/delta", map[string]string{"turnId": "during", "itemId": "same", "delta": "partial"})
		h.settle()
		h.expect("earlier answer", "partial")
		d.owner.PhaseChanged(client.PhaseChange{Link: client.Link{Endpoint: "local", Generation: d.gen}, Phase: client.PhaseReconnecting})
		h.settle()
		d.turns = append(d.turns, frozenTurn("during", rpc.StatusCompleted, d.header("same", rpc.KindAgent, nil, fieldData{name: "text", data: "partial now complete"})))
		h.submit(state.Connect{Endpoint: "local"})
		h.settle()
		var rows []string
		for _, node := range h.nodes {
			label := node.Desc.Label
			if node.Desc.Class != semantic.Button && (strings.Contains(label, "answer") || strings.Contains(label, "partial")) {
				rows = append(rows, label)
			}
		}
		if want := []string{"earlier answer", "partial now complete"}; !slices.Equal(rows, want) {
			t.Fatalf("reconnected messages %q, want %q", rows, want)
		}
	})
}
