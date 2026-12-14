package tui

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPresetSignInGuidance(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.openList(&listPanel{kind: presetKind})
	err := rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: "signin"})
	err.Message = "Sign in with /login openai"
	m.applyPresetSet(resultMsg{err: err})
	if !strings.Contains(m.list.err, "/login openai") || strings.Contains(m.list.err, "/preset") {
		t.Fatalf("picker recovery = %q, want only the provider sign-in command", m.list.err)
	}
}
