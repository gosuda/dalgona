package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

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
