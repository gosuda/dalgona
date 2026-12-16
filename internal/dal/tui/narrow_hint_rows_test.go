package tui

import (
	"fmt"
	"strings"
	"testing"
)

func TestPanelHintsNeverLoseTrailingActions(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	s := &m.screen
	for width := 20; width <= 120; width++ {
		s.width = width
		for _, hint := range []string{
			listHint, modelHint, presetHint, queueHint, historyHint, settingsHint, helpHint,
			loginProvidersHint, loginMethodsHint, loginKeyHint, loginWaitingHint, loginManualHint, loginCancelHint,
			"Tab separate paths · Ctrl+U clear · Enter save · Esc close", "Tab load more · ↑/↓ choose · Enter open",
			"Search with 3+ characters per word · " + listHint, "Searching threads… · Enter open · Esc close",
			"Enter start · Esc keep", "Enter clear · Esc keep", "Enter compact · Esc keep", "Enter restore · Esc keep",
			"Enter revert · Esc keep", "Enter rewind · Esc keep", "Enter ask · Esc close", "a ask again · Esc close",
			"c copy · i insert quote · a ask again · Esc close", "c copy issue URL · Esc close", "Enter hand off · Esc close",
			"Enter submit GitHub issue · c copy bundle path · Esc close", "↑/↓ choose · Space toggle · r reconnect · Esc close",
			"↑/↓ scroll · r refresh · Esc close", "Enter continue · Esc close", "Enter confirm · Esc close", "Esc stop setup",
			"Tab cards/graph · ↑/↓ scroll · o full graph · r refresh · Esc close",
		} {
			checkWholePanelHints(t, s, []string{hint})
		}
		checkWholePanelHints(t, s, []string{"↑/↓ choose · Enter select · C connect · D disconnect", "A add SSH · P pair device · Esc close"})
	}
}

func TestApprovalHintsKeepBothLogicalRows(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	for width := 20; width <= 120; width++ {
		m.screen.width = width
		checkWholePanelHints(t, &m.screen, approvalChoices(&m.screen, 0, true))
		checkWholePanelHints(t, &m.screen, approvalChoices(&m.screen, 0, false))
		checkWholePanelHints(t, &m.screen, steerApprovalChoices(&m.screen, 0))
	}
}

func checkWholePanelHints(t *testing.T, s *screenState, actions []string) {
	t.Helper()
	want := stripANSI(strings.Join(actions, " · "))
	if got := stripANSI(strings.Join(s.panelActions(actions, 9), " ")); strings.ReplaceAll(got, " · ", " ") != strings.ReplaceAll(want, " · ", " ") {
		t.Fatalf("%d: split changed hints: got %q, want %q", s.width, got, want)
	}
	p := panelView{layout: panelApproval, actions: actions, body: []string{"item"}, cursor: -1}
	lines := framePanel(s, p, 9)
	if len(lines) != 9 || !strings.Contains(stripANSI(lines[1]), "item") {
		t.Fatalf("%d: lost body or changed panel height: %q", s.width, lines)
	}
	text := stripANSI(strings.Join(lines, "\n"))
	for _, line := range lines {
		if s.cells(line) > min(78, s.width-1) {
			t.Fatalf("%d: overlong row %q", s.width, line)
		}
	}
	for hint := range strings.SplitSeq(want, " · ") {
		if s.cells(hint) > s.width-1 {
			continue
		}
		_, rest, found := strings.Cut(text, hint)
		if !found {
			t.Fatalf("%d: missing whole hint %q in %q", s.width, hint, stripANSI(strings.Join(lines, "\n")))
		}
		text = rest
	}
}

func TestOverflowCueKeepsCountAndScrollKeys(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	body := make([]string, 109)
	for i := range body {
		body[i] = "item"
	}
	for width := 20; width <= 120; width++ {
		m.screen.width = width
		lines := framePanel(&m.screen, panelView{layout: panelHelp, body: body, actions: []string{helpHint}, cursor: -1}, 12)
		if len(lines) != 12 {
			t.Fatalf("%d: cue changed height to %d", width, len(lines))
		}
		for _, line := range lines {
			if m.screen.cells(line) > min(78, width-1) {
				t.Fatalf("%d: overlong cue row %q", width, line)
			}
		}
		text := stripANSI(strings.Join(lines, "\n"))
		count := len(body) - strings.Count(text, "item")
		requireOverflowCue(t, width, count, text)
	}
}

func requireOverflowCue(t *testing.T, width, count int, text string) {
	t.Helper()
	if width < 61 {
		assertContains(t, text, fmt.Sprintf("↓ %d more", count))
		if strings.Contains(text, "Ctrl+O full view") {
			t.Fatalf("%d: ordinary cue offers unrelated Review: %q", width, text)
		}
		return
	}
	for _, hint := range []string{fmt.Sprintf("↓ %d more lines", count), "Ctrl+O full view", "↑/↓ scroll"} {
		_, rest, found := strings.Cut(text, hint)
		if !found {
			t.Fatalf("%d: missing cue %q in %q", width, hint, text)
		}
		text = rest
	}
}
