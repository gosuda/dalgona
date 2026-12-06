package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestApprovalTitlePaintsWaitingDim(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m, _ = drive(t, m, serverRequestMsg{
		method: "item/commandExecution/requestApproval",
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"ls"}`),
		answer: make(chan requestAnswer, 1),
	})
	title := m.approvalPanel().title
	if !strings.Contains(title, m.screen.theme.paint(roleDim, "Waiting")) {
		t.Fatalf("approval title %q does not paint Waiting dim", title)
	}
	if warn := m.screen.theme.paint(roleWarningText, "Waiting"); warn != "Waiting" && strings.Contains(title, warn) {
		t.Fatalf("approval title %q paints Waiting as a warning", title)
	}
}

func TestToolRowPaintsWorkingDim(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	lines := m.renderItem(rpc.Item{Type: "commandExecution", Command: "go test", Status: "inProgress"}, verbosityMedium)
	if !strings.Contains(lines[0], m.screen.theme.paint(roleDim, "Working")) {
		t.Fatalf("tool row %q does not paint Working dim", lines[0])
	}
}

func TestNerdQueueShowsGlyphThenCount(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.width = 100
	m.screen.iconsSetting = "nerd"
	row := bandRowOf(m)
	if !strings.Contains(row, "\U000f051f   2") || strings.Contains(row, "+") {
		t.Fatalf("nerd queue field in %q, want the timer glyph, a space, and the count without +", row)
	}
}

func TestNerdFontNameBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		nerd bool
	}{
		{"JetBrainsMono Nerd Font Mono", true},
		{"Hack nerdfont", true},
		{"Hack NF", true},
		{"JetBrainsMono NFM", true},
		{"JetBrainsMono NFP", true},
		{"FiraCodeNF-Regular", true},
		{"FiraCode NFM-Bold", true},
		{"INFO Sans", false},
		{"NFL Mono", false},
		{"Menlo", false},
		{"Hack NFX", false},
	}
	for _, tc := range cases {
		m := newTestModel(nil, Options{})
		m.applyCapability(tea.CapabilityMsg{Content: kittyFontQuery + "=" + tc.name})
		if m.screen.kittyNerd != tc.nerd {
			t.Errorf("font %q: nerd %v, want %v", tc.name, m.screen.kittyNerd, tc.nerd)
		}
	}
}

func TestLiveDotAlternatesEveryHalfSecond(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m, _ = drive(t, m, tea.EnvMsg([]string{"TERM=xterm-256color"}))
	if m.screen.spin.Spinner.FPS != 500*time.Millisecond {
		t.Fatalf("motion on ticks every %v, want 500ms", m.screen.spin.Spinner.FPS)
	}
	want := []rune{'\u25aa', '\u25ab', '\u25aa'}
	for i, glyph := range want {
		if i > 0 {
			m, _ = drive(t, m, m.screen.spin.Tick())
		}
		row := stripANSI(m.liveRow())
		first := strings.TrimLeft(row, " ")
		if r := []rune(first); len(r) == 0 || r[0] != glyph {
			t.Fatalf("frame %d: live row %q, want U+%04X first", i, row, glyph)
		}
	}
}
