package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestMentionOffersOnlyDelegableEfforts(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m.thread.models = []rpc.Model{{ID: "vendor/child", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "turbo"}, {ReasoningEffort: "high"}}}}
	m, cmd := typeCommand(t, m, "@m:vendor/child:")
	m = runFileSearch(t, m, cmd)
	assertContains(t, stripANSI(m.View().Content), "vendor/child:high")
	assertIDs(t, "efforts", m.input.popup.items, "vendor/child:high")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.input.composer.Value(); got != "@vendor/child:high " {
		t.Fatalf("accepted %q", got)
	}
}

func TestMentionWarningRendered(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m.thread.id = "thread-1"
	m, _ = drive(t, m, rawNote("warning", `{"threadId":"thread-1","message":"@local/missing is not in the model catalog"}`))
	assertContains(t, stripANSI(m.View().Content), "@local/missing is not in the model catalog")
}

func TestMentionRolePrecedesModels(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &humaneCaller{presets: rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{"advisor": {Model: "vendor/mentor"}}}})
	m.thread.id = "thread-1"
	m, cmd := typeCommand(t, m, "@m:")
	m = runResults(t, m, cmd)
	assertContains(t, stripANSI(m.View().Content), "vendor/mentor")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.input.composer.Value(); got != "@advisor " {
		t.Fatalf("accepted %q", got)
	}
}

func TestMentionOpenedDuringStartupReceivesThreadRoles(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &humaneCaller{presets: rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{"smol": {Model: "vendor/small"}}}})
	m, _ = typeCommand(t, m, "@m:")
	m, cmd := drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "thread-1"}}})
	m = runResults(t, m, cmd)
	assertContains(t, stripANSI(m.View().Content), "vendor/small")
}
