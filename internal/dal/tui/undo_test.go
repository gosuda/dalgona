package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var (
	undoKey = press('_', tea.ModCtrl, "")
	redoKey = press('^', tea.ModCtrl, "")
)

func assertDraft(t *testing.T, m model, step, text string, cursor int) {
	t.Helper()
	c := m.input.composer
	if got := c.Expanded(); got != text || c.cursor != cursor {
		t.Fatalf("%s: draft = %q with the caret at %d, want %q with the caret at %d", step, got, c.cursor, text, cursor)
	}
}

func TestUndoRestoresAKilledLineAndRedoKillsItAgain(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m = typeText(t, m, "hello world")
	m = pressKeys(t, m, press(tea.KeyLeft, 0, ""), press(tea.KeyLeft, 0, ""), press('u', tea.ModCtrl, ""))
	assertDraft(t, m, "ctrl+u", "ld", 0)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo", "hello world", 9)
	m, _ = drive(t, m, redoKey)
	assertDraft(t, m, "redo", "ld", 0)
	m, _ = drive(t, m, redoKey)
	assertDraft(t, m, "redo with nothing to redo", "ld", 0)
}

func TestUndoTakesBackOnePasteAsOneStepWithItsExactScalars(t *testing.T) {
	t.Parallel()
	const pasted = "cafe\u0301\n\u1100\u1161\u11a8 \U000f0001"
	m, _ := corpusModel(t)
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, tea.PasteMsg{Content: pasted})
	assertDraft(t, m, "paste", "ab"+pasted, 13)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the paste", "ab", 2)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the typed run", "", 0)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo with nothing to undo", "", 0)
	m = pressKeys(t, m, redoKey, redoKey)
	assertDraft(t, m, "redo both steps", "ab"+pasted, 13)
}

func TestUndoRemovesAPasteChipAndRedoReturnsIt(t *testing.T) {
	t.Parallel()
	pasted := pasteLines(11)
	m, _ := corpusModel(t)
	m, _ = drive(t, m, tea.PasteMsg{Content: pasted})
	if len(m.input.composer.chips) != 1 {
		t.Fatalf("paste made %d chips, want 1", len(m.input.composer.chips))
	}
	m, _ = drive(t, m, undoKey)
	if c := m.input.composer; len(c.chips) != 0 || c.Expanded() != "" {
		t.Fatalf("undo left %d chips and %q, want an empty draft", len(c.chips), c.Expanded())
	}
	m, _ = drive(t, m, redoKey)
	if c := m.input.composer; len(c.chips) != 1 || c.Expanded() != pasted || c.lead != 1 {
		t.Fatalf("redo left %d chips, lead %d and %q, want the chip with the caret after it", len(c.chips), c.lead, c.Expanded())
	}
}

func TestUndoReturnsAChipToItsPlaceAfterTextTypedBeforeIt(t *testing.T) {
	t.Parallel()
	pasted := pasteLines(11)
	m, _ := corpusModel(t)
	m, _ = drive(t, m, tea.PasteMsg{Content: pasted})
	m, _ = drive(t, m, press(tea.KeyHome, 0, ""))
	m = typeText(t, m, "ab")
	assertDraft(t, m, "typed before the chip", "ab"+pasted, 2)
	m, _ = drive(t, m, undoKey)
	if c := m.input.composer; len(c.chips) != 1 || c.chips[0].at != 0 || c.Expanded() != pasted {
		t.Fatalf("undo left %d chips and %q, want the chip alone at the start", len(c.chips), c.Expanded())
	}
	m, _ = drive(t, m, redoKey)
	if c := m.input.composer; len(c.chips) != 1 || c.chips[0].at != 2 || c.Expanded() != "ab"+pasted {
		t.Fatalf("redo left %d chips and %q, want the chip after the typed text", len(c.chips), c.Expanded())
	}
}

func TestANewEditAfterUndoDropsTheRedoSteps(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, undoKey)
	m = typeText(t, m, "c")
	m, _ = drive(t, m, redoKey)
	assertDraft(t, m, "redo after a new edit", "c", 1)
}

func TestACaretMoveEndsATypedRun(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
	m = typeText(t, m, "cd")
	assertDraft(t, m, "typed", "acdb", 3)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the second run", "ab", 1)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the first run", "", 0)
}

func TestACommittedTextOfSeveralClustersIsOneUndoStep(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m = typeText(t, m, "a")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyExtended, Text: "한글"})
	m = typeText(t, m, "b")
	assertDraft(t, m, "typed", "a한글b", 4)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the typed b", "a한글", 3)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the committed text", "a", 1)
}

func TestUndoTakesBackACompletionAsOneStep(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m, _ = typeCommand(t, m, "/mod")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	assertDraft(t, m, "tab", "/model ", 7)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the completion", "/mod", 4)
	m, _ = drive(t, m, redoKey)
	assertDraft(t, m, "redo the completion", "/model ", 7)
}

func TestEveryUndoAndRedoKeyActs(t *testing.T) {
	t.Parallel()
	undo := []tea.KeyPressMsg{press('_', tea.ModCtrl, ""), press('-', tea.ModCtrl, ""), press('-', tea.ModCtrl|tea.ModShift, "")}
	redo := []tea.KeyPressMsg{press('^', tea.ModCtrl, ""), press('6', tea.ModCtrl|tea.ModShift, "")}
	for _, back := range undo {
		for _, forward := range redo {
			m, _ := corpusModel(t)
			m = typeText(t, m, "ab")
			m, _ = drive(t, m, back)
			assertDraft(t, m, back.String(), "", 0)
			m, _ = drive(t, m, forward)
			assertDraft(t, m, forward.String(), "ab", 2)
		}
	}
}

func TestASentDraftLeavesNothingToUndo(t *testing.T) {
	t.Parallel()
	m, caller := corpusModel(t)
	m = typeText(t, m, "sent")
	m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
	m = typeText(t, m, "x")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, command, "Enter did not send the prompt")
	assertTurnStartText(t, caller, "senxt")
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo after send", "", 0)
}

func TestUndoKeepsTheHundredNewestSteps(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	for range 105 {
		m, _ = drive(t, m, tea.PasteMsg{Content: "x"})
	}
	for range 105 {
		m, _ = drive(t, m, undoKey)
	}
	assertDraft(t, m, "105 undos of 105 pastes", "xxxxx", 5)
}

func TestHelpListsUndoAndRedo(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	body := stripANSI(strings.Join(m.helpBody(), "\n"))
	if !slices.ContainsFunc(strings.Split(body, "\n"), func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), "ctrl+-, ctrl+^") && strings.HasSuffix(line, "undo and redo an edit of the draft")
	}) {
		t.Fatalf("help lacks the undo and redo row:\n%s", body)
	}
}

func TestEnterAfterABackslashIsItsOwnUndoStep(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m = typeText(t, m, "ab\\")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertDraft(t, m, "enter after a backslash", "ab\n", 3)
	m = typeText(t, m, "c")
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the typed c", "ab\n", 3)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo the line break", "ab\\", 3)
	m, _ = drive(t, m, redoKey)
	assertDraft(t, m, "redo the line break", "ab\n", 3)
}

func TestDownToTheDraftDiscardsTheUndoStepsOfTheRecalledPrompt(t *testing.T) {
	t.Parallel()
	m, _ := corpusModel(t)
	m.input.history.add("sent", "")
	m = typeText(t, m, "draft")
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	assertDraft(t, m, "up", "sent", 4)
	m = typeText(t, m, "x")
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	assertDraft(t, m, "down", "draft", 5)
	m, _ = drive(t, m, undoKey)
	assertDraft(t, m, "undo after the draft returns", "draft", 5)
}
