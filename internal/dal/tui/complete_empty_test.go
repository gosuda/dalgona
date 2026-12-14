package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestStartupRoleAcceptanceReplacesOnlyMention(t *testing.T) {
	t.Parallel()
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyTab}, {Code: tea.KeyEnter}} {
		m := mentionModel(t, &humaneCaller{presets: rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{"smol": {Model: "vendor/small"}}}})
		m = typeKeys(t, m, "ask  now")
		for range " now" {
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyLeft})
		}
		m = typeKeys(t, m, "@m:")
		cmd := m.applyResult(resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "thread-1"}}})
		m = rawUpdate(t, m, cmd())
		assertContains(t, stripANSI(m.popupLines()[0]), "vendor/small")
		m, _ = drive(t, m, key)
		if got := m.input.composer.Value(); got != "ask @smol  now" {
			t.Errorf("%s after startup left draft %q, want %q", key, got, "ask @smol  now")
		}
	}
}

func TestEmptyPaletteNamesNextStep(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ draft, action string }{
		{"@m:", "/login"},
		{"@", "Type a file or symbol name"},
		{"/zzzzzzzz", "/help"},
	} {
		m := typeKeys(t, paletteModel(t), tc.draft)
		assertContains(t, stripANSI(m.popupLines()[0]), tc.action)
	}
}

func TestEmptySearchSuggestsAnotherName(t *testing.T) {
	t.Parallel()
	for _, draft := range []string{"@zzzzzzzz", "@m:zzzzzzzz"} {
		m := mentionModel(t, &fileSearchCaller{})
		m, command := typeCommand(t, m, draft)
		m = runFileSearch(t, m, command)
		assertContains(t, stripANSI(m.popupLines()[0]), "Try another")
	}
}
