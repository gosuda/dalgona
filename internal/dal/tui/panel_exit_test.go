package tui

import (
	"strings"
	"testing"
	"testing/synctest"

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

func TestReviewCommandDoesNotActOnUnderlyingDecision(t *testing.T) {
	t.Parallel()
	for _, panel := range []string{"approval", "confirmation"} {
		t.Run(panel, func(t *testing.T) {
			t.Parallel()
			answer := make(chan requestAnswer, 1)
			m, pending := exitDecisionModel(t, panel, answer)
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
			m = askKeys(t, armModel(m), "review")
			if !m.View().AltScreen {
				t.Fatal("Review did not open over the decision")
			}
			m = typeKeys(t, m, "/exi")
			m, _ = drive(t, m, tea.PasteMsg{Content: "t"})
			m = typeKeys(t, m, "y")
			m = askKeys(t, m, "enter", "esc")
			if m.quitting || len(m.approvals) != pending || (panel == "confirmation" && m.confirm == nil) {
				t.Fatal("editing or abandoning the command acted on the decision")
			}
			assertComposerValue(t, m.input.composer, "")
			assertQuestionUnsent(t, answer)
			if panel == "approval" {
				askKeys(t, armModel(m), "y")
				assertAccepted(t, answer)
			}
		})
	}
}

func TestReviewCommandNeverRunsInShell(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"!", "!!"} {
		t.Run(prefix+" Enter", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				checkReviewShellCommand(t, prefix, "/exit", tea.KeyEnter)
			})
		})
		t.Run(prefix+" Esc", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				checkReviewShellCommand(t, prefix, "/ex", tea.KeyEscape)
			})
		})
	}
}

func checkReviewShellCommand(t *testing.T, prefix, draft string, key rune) {
	t.Helper()
	caller := new(shellCaller)
	m, _ := drive(t, runningModel(caller), tea.WindowSizeMsg{Width: 80, Height: 24})
	m = shellType(t, m, prefix)
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedApproval("req-1", "cmd1", answer))
	m = askKeys(t, armModel(m), "review")
	if !m.View().AltScreen {
		t.Fatal("Review did not open over the approval")
	}
	m = typeKeys(t, m, draft)
	askScreen(t, m, "› "+draft)
	m, cmd := updateWithCommand(t, m, press(key, 0, ""))
	if key == tea.KeyEnter {
		assertContains(t, strings.Join(pendingText(m.out.pending), "\n"), "--resume t1")
	}
	m = rawUpdate(t, m, dockQueryTimeoutMsg{query: m.anchorState().query})
	m, quit := finishRows(t, m, cmd, quitReturned)
	assertQuestionUnsent(t, answer)
	if quit != (key == tea.KeyEnter) || len(caller.calls) != 0 || len(m.approvals) != 1 {
		t.Fatalf("quit=%t RPCs=%v pending approvals=%d", quit, caller.calls, len(m.approvals))
	}
	if key == tea.KeyEscape {
		m, _ = drive(t, m, requestResolved("t1", "req-1", "cancelled"))
		assertComposerValue(t, m.input.composer, "")
		if got := strings.TrimSpace(m.promptGlyph()); got != prefix {
			t.Fatalf("after Esc and approval resolution, got %q prompt, want %q", got, prefix)
		}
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
