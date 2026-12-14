package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestReviewCommandHeaderExposesTerminalControls(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = rawUpdate(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":4,"item":{"type":"commandExecution","id":"c","command":"echo \u001b[31m\u007f\u009b","commandActions":[],"cwd":"/work","status":"completed","aggregatedOutput":"witness","exitCode":0}}`)))
	m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
	assertContains(t, ansi.Strip(m.View().Content), "echo <U+001B>[31m<U+007F><U+009B>")
}

func TestReviewCommandHeaderDistinguishesBidiFromLiteralAfterCompletion(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = rawUpdate(t, m, commandOutput("echo 界e\u0301\u202e<U+202E>", "witness"))
	m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "witness") {
		t.Fatalf("completed output absent from review: %q", view)
	}
	for line := range strings.SplitSeq(view, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "$") && strings.Contains(line, "echo") {
			if !strings.Contains(line, "echo 界e\u0301<U+202E><U+003C>U+202E>") {
				t.Fatalf("review header lost the distinction between override and literal: %q", line)
			}
			return
		}
	}
	t.Fatalf("command header absent from review: %q", view)
}
