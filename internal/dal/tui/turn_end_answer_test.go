package tui

import (
	"strings"
	"testing"
)

func TestTurnEndKeepsStreamedAnswerOfItemThatNeverCompleted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, delta, want string }{
		{"paragraph", "First paragraph done.\n\nSecond paragraph is half", "Second paragraph is half"},
		{"diagram fence", "Intro.\n\n```mermaid\ngraph TD\n  A --> B\n", "A --> B"},
	} {
		for _, status := range []string{"interrupted", "failed"} {
			t.Run(tc.name+"/"+status, func(t *testing.T) {
				t.Parallel()
				m := newTestModel(nil, Options{})
				m.screen.width = 120
				m, _ = drive(t, m, turnStartedMsg())
				m, _ = drive(t, m, agentStarted("a1"))
				m, _ = drive(t, m, agentDelta("a1", tc.delta))
				m, _ = drive(t, m, turnCompleted(status))
				if got := stripANSI(committedText(m) + m.liveRow()); !strings.Contains(got, tc.want) {
					t.Fatalf("after a %s turn the transcript = %q, want the streamed %q kept", status, got, tc.want)
				}
			})
		}
	}
}

func TestCarriageReturnSplitAcrossDeltasRendersAsOneDelta(t *testing.T) {
	t.Parallel()
	const final = `{"threadId":"t1","turnId":"turn-1","item":{"type":"agentMessage","id":"a1","text":"line one\r\nline two\n\nend"}}`
	run := func(deltas ...string) string {
		m := newTestModel(nil, Options{})
		m.screen.width = 120
		m, _ = drive(t, m, turnStartedMsg())
		m, _ = drive(t, m, agentStarted("a1"))
		for _, delta := range deltas {
			m, _ = drive(t, m, agentDelta("a1", delta))
		}
		m, _ = drive(t, m, notificationMsg{method: "item/completed", params: []byte(final)})
		return stripANSI(committedText(m))
	}
	whole := run("line one\r\nline two\n\nend")
	if split := run("line one\r", "\nline two\n\nend"); split != whole || strings.Contains(split, "U+000D") {
		t.Fatalf("CRLF split across deltas committed %q, want %q as from one delta", split, whole)
	}
}
