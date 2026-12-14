package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPanelExitDoesNotSaveSettings(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.openSettings()
	m = typeKeys(t, m, "/exit")
	if m.settings != nil || m.input.composer.Value() != "/exit" {
		t.Fatal("Settings swallowed the slash command")
	}
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting {
		t.Fatal("command did not quit")
	}
}

func TestPanelExitDoesNotLoadHistory(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.openHistorySearch()
	m = typeKeys(t, m, "/exit")
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting {
		t.Fatal("history treated /exit as a search on Enter")
	}
}

func TestPanelExitDoesNotAnswerApproval(t *testing.T) {
	t.Parallel()
	answer := make(chan requestAnswer, 1)
	m, _ := drive(t, newTestModel(nil, Options{}), commandApprovalRequest(answer))
	m = typeKeys(t, armModel(m), "/exit")
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if m.quitting || len(m.approvals) != 1 || len(answer) != 0 || m.composerHasDraft() {
		t.Fatal("slash command bypassed the pending approval")
	}
}
