package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func mentionModel(t *testing.T, caller caller) model {
	t.Helper()
	m := newTestModel(caller, Options{Cwd: "/work"})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m, _ = drive(t, m, resultMsg{op: "levels", value: &rpc.ModelListResponse{Data: []rpc.Model{
		{ID: "openai/gpt-5", DisplayName: "GPT-5"},
		{ID: "secret/gpt-hidden", Hidden: true},
		{ID: "anthropic/opus", DisplayName: "Opus"},
		{ID: "openai/gpt-4", DisplayName: "GPT-4"},
		{ID: "openai/gpt-mini"},
		{ID: "local/gpt-small"},
		{ID: "local/gpt-tiny"},
		{ID: "local/g_p_t"},
	}}})
	return m
}

func TestExactPaletteRejectsArgumentsAndChips(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"/clear", "/exit"} {
		for _, tail := range []string{" arg", pasteLines(12)} {
			m := mentionModel(t, &fileSearchCaller{})
			m, _ = drive(t, m, tea.PasteMsg{Content: tail})
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyHome})
			m, _ = typeCommand(t, m, name)
			if m.input.popup == nil || len(m.input.popup.items) == 0 || m.input.popup.selected() != name[1:] {
				t.Fatalf("missing palette for %s", name)
			}
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.notice != "usage: "+name || m.input.composer.Expanded() != name+tail {
				t.Errorf("%s with %d pasted bytes: notice %q, draft preserved %v", name, len(tail), m.notice, m.input.composer.Expanded() == name+tail)
			}
		}
	}
}
