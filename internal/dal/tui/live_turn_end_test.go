package tui

import (
	"strings"
	"testing"
)

func TestTurnEndClearsActivityOfItemsThatNeverCompleted(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"interrupted", "failed", "completed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m.screen.width = 160
			m, _ = drive(t, m, turnStartedMsg())
			m, _ = drive(t, m, notificationMsg{method: "item/started", params: []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"commandExecution","id":"c1","command":"sleep 30"}}`)})
			m, _ = drive(t, m, notificationMsg{method: "item/started", params: []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"agentMessage","id":"a1"}}`)})
			m, _ = drive(t, m, notificationMsg{method: "item/agentMessage/delta", params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"Starting."}`)})
			if row := stripANSI(m.liveRow()); !strings.Contains(row, "Running sleep 30") {
				t.Fatalf("live row while the turn runs = %q, want the running command", row)
			}
			m, _ = drive(t, m, turnCompleted(status))
			row := stripANSI(m.liveRow())
			for _, stale := range []string{"Starting.", "Running sleep 30", "Writing"} {
				if strings.Contains(row, stale) {
					t.Fatalf("live row after a %s turn = %q, want no activity %q of an item that never completed", status, row, stale)
				}
			}
		})
	}
}
