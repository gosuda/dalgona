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

func TestShiftedSlashExitsApprovalWithoutConsent(t *testing.T) {
	t.Parallel()
	answer := make(chan requestAnswer, 1)
	m, _ := exitDecisionModel(t, "approval", answer)
	m, _ = updateWithCommand(t, armModel(m), press('7', tea.ModShift, "/"))
	m = typeKeys(t, m, "exit")
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting || len(answer) != 0 || len(m.approvals) != 1 {
		t.Fatalf("quit=%t answers=%d pending=%d", m.quitting, len(answer), len(m.approvals))
	}
}

func TestPanelExitLeavesDecisionsUnanswered(t *testing.T) {
	t.Parallel()
	for _, panel := range []string{"approval", "question", "confirmation", "review"} {
		t.Run(panel, func(t *testing.T) {
			t.Parallel()
			checkDecisionExit(t, panel)
		})
	}
}

func checkDecisionExit(t *testing.T, panel string) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m, pending := exitDecisionModel(t, panel, answer)
	m.queue = []followup{{text: "later"}}
	m = typeKeys(t, armModel(m), "/exit")
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if len(m.approvals) != pending || len(answer) != 0 {
		t.Fatalf("pending=%d answers=%d", len(m.approvals), len(answer))
	}
	if !m.quitting || m.composerHasDraft() {
		t.Fatalf("quit=%t draft=%q", m.quitting, m.input.composer.Value())
	}
}

func exitDecisionModel(t *testing.T, panel string, answer chan requestAnswer) (model, int) {
	t.Helper()
	m := newTestModel(nil, Options{})
	pending := 0
	switch panel {
	case "approval":
		m, _ = drive(t, m, commandApprovalRequest(answer))
		pending = 1
	case "question":
		m, _ = drive(t, m, questionRequest(answer, choiceQuestion("q1")))
		pending = 1
	case "confirmation":
		m.openConfirm(confirmation{kind: confirmClear})
	case "review":
		m.commit("review", []string{"entry"})
		m.openReview()
	}
	return m, pending
}
