package tui

import (
	"strings"
	"testing"
)

func TestRecoveredAnswerNeverPrintsOnlyTheObservedSuffix(t *testing.T) {
	t.Parallel()
	const answer = "Starting.\n\nMiddle.\n\nFinished."
	for cut := 0; cut <= len(answer); cut++ {
		m := playTerminal(newModel(nil, Options{}, nil))
		m.screen.width = 100
		m = loadThread(t, m)
		m, _ = drive(t, m, agentStarted("a1"))
		m, _ = drive(t, m, agentDelta("a1", answer[:cut]))
		m, _ = drive(t, m, resultMsg{op: "resumed", value: resumedTurn()})
		m, _ = drive(t, m, agentStarted("a1"))
		m, _ = drive(t, m, agentDelta("a1", answer[cut:]))
		m, _ = drive(t, m, agentCompleted("a1", answer))
		var rows []string
		for _, row := range m.out.entries {
			if strings.HasPrefix(row.key, "block:") {
				rows = append(rows, strings.TrimSpace(stripANSI(row.text)))
			}
		}
		if got := strings.Join(rows, "\n\n"); got != answer {
			t.Fatalf("cut %d: printed %q, want %q", cut, got, answer)
		}
	}
}
