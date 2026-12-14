//go:build gui

package composer

import (
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestFullQueueExplainsWhenToRetry(t *testing.T) {
	h := newHarness(t, Host{})
	h.view.openThread("turn-1")
	h.view.followUps[testKey] = []state.FollowUp{{ID: 1, Text: strings.Repeat("x", followUpBytes)}}
	h.focus()
	h.typeText("one more")
	h.press(key.NameReturn, key.ModAlt)
	if !h.showsPrefix("Wait for the active turn") {
		t.Fatalf("missing queue recovery action: %q", h.dock.notice.text)
	}
}

func TestRepeatedShellSubmitExplainsPendingPermission(t *testing.T) {
	h := idleHarness(t, Host{})
	h.typeText("!ls")
	h.press(key.NameReturn, 0)
	h.press(key.NameReturn, 0)
	if !h.showsPrefix("Answer the terminal permission request") || len(intentsOf[state.RunShell](h)) != 1 {
		t.Fatalf("expected permission recovery without resubmission, got %q", h.dock.notice.text)
	}
}
