package tui

import (
	"strings"
	"testing"
)

func TestOversizedHintsKeepEveryWord(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 20
	for _, hint := range []string{loginManualHint, loginWaitingHint, "Enter submit GitHub issue · c copy bundle path · Esc close", new(listPanel).resumeHint()} {
		lines := m.screen.panelActions([]string{hint}, 12)
		for _, row := range lines {
			if m.screen.cells(row) > 19 {
				t.Errorf("hint exceeds available cells: %q", row)
			}
		}
		if strings.ReplaceAll(strings.Join(lines, " "), " · ", " ") != strings.ReplaceAll(hint, " · ", " ") {
			t.Errorf("lost words from %q: %q", hint, lines)
		}
	}
	word := strings.Repeat("界", 12)
	rows := m.screen.panelActions([]string{word}, 12)
	if len(rows) != 2 || strings.Join(rows, "") != word || m.screen.cells(rows[0]) != 18 {
		t.Fatalf("overlong word split: %q", rows)
	}
}
