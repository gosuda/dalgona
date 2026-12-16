package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const nerdReply = "kitty-query-font_family=JetBrainsMono Nerd Font Mono"

func probingKittyModel(t *testing.T) model {
	t.Helper()
	m := bandModel("/work/ws")
	m.screen.width = 80
	m.screen.iconsSetting = "auto"
	cmd := m.applyEnvMsg(tea.EnvMsg{"TERM=xterm-kitty", "LANG=C.UTF-8", "KITTY_WINDOW_ID=1"})
	if sent := kittyQueryCount(cmd); sent != 1 {
		t.Fatalf("eligible terminal sent %d font queries, want 1", sent)
	}
	return m
}

func TestGlyphProfilesPreserveFolderTextAndContext(t *testing.T) {
	t.Parallel()
	const folder = "文 · ↑"
	for _, tc := range []struct {
		setting, effort, approval, sandbox, folder, queue, context string
	}{
		{"auto", "auto · ⣿", "✓ auto", "⊡ workspace", "▸", "+2 queued", "Context 25%"},
		{"unicode", "auto · ⣿", "✓ auto", "⊡ workspace", "▸", "+2 queued", "Context 25%"},
		{"nerd", "auto · \U000f0874", "\U000f167a auto", "\U000f03d7 workspace", "\U000f0256", "\U000f051f   2 queued", "\ue391  Context 25%"},
		{"ascii", "auto : 4", "A auto", "W workspace", "/", "+2 queued", "Context 25%"},
	} {
		m := bandModel("/work/" + folder)
		m.screen.width, m.screen.iconsSetting = 120, tc.setting
		cmd := m.applyEnvMsg(tea.EnvMsg{"TERM=xterm-kitty", "KITTY_WINDOW_ID=1", "LANG=en_US.UTF-8", "NO_COLOR=1"})
		if tc.setting != "auto" && kittyQueryCount(cmd) != 0 {
			t.Errorf("explicit %s requested a font", tc.setting)
		}
		m.thread.turnID, m.thread.turnEffort, m.thread.turnEffortAuto = "turn", new("high"), true
		row := bandRowOf(m)
		assertContains(t, row, tc.effort, tc.approval, tc.sandbox, tc.folder+" "+folder, tc.queue, tc.context)
		if tc.setting != "nerd" && strings.Contains(row, "\ue391") {
			t.Fatalf("%s unexpectedly rendered a moon: %q", tc.setting, row)
		}
	}
}

func TestGlyphLocalePrecedenceBeforeKitty(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		env      tea.EnvMsg
		queries  int
		approval string
	}{
		{tea.EnvMsg{"TERM=linux", "LANG=en_US.UTF-8"}, 0, "A"},
		{tea.EnvMsg{"TERM=dumb", "LC_ALL=UTF-8"}, 0, "A"},
		{tea.EnvMsg{"LC_ALL=C", "LC_CTYPE=UTF-8", "LANG=en_US.UTF-8"}, 0, "A"},
		{tea.EnvMsg{"LC_ALL=", "LC_CTYPE=POSIX", "LANG=en_US.UTF-8"}, 0, "A"},
		{tea.EnvMsg{"LANG=de_DE.ISO-8859-1@UTF-8"}, 0, "A"},
		{tea.EnvMsg{"LANG=en_US.UTF-8legacy"}, 0, "A"},
		{tea.EnvMsg{"LC_ALL=C.UtF8", "LC_CTYPE=C", "LANG=C"}, 1, "✓"},
		{tea.EnvMsg{"LC_CTYPE=UTF-8", "LANG=C"}, 1, "✓"},
		{tea.EnvMsg{"LC_ALL=", "LC_CTYPE=", "LANG=de_DE.utf-8@euro"}, 1, "✓"},
		{tea.EnvMsg{"TERM=xterm-kitty"}, 1, "✓"},
	} {
		env := slices.Concat(tc.env, tea.EnvMsg{"KITTY_WINDOW_ID=1"})
		for _, first := range []bool{true, false} {
			m := bandModel("/work/ws")
			setting := &settingsReply{Settings: []settingValue{{Key: "icons", Value: "auto"}}}
			var initial tea.Cmd
			if first {
				initial = m.applyEnvMsg(env)
			}
			sent := kittyQueryCount(initial, m.applySettings(setting), m.applyEnvMsg(env))
			if got := bandItem(m, "approval"); sent != tc.queries || got != tc.approval {
				t.Errorf("%v env first=%t: %d queries and %q, want %d and %q", env, first, sent, got, tc.queries, tc.approval)
			}
		}
	}
}

func TestGlyphUnsolicitedReplyCannotSelectNerd(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.iconsSetting = "unicode"
	m.applyEnvMsg(tea.EnvMsg{"TERM=xterm-kitty", "KITTY_WINDOW_ID=1", "LANG=C.UTF-8"})
	m.screen.iconsSetting = "auto"
	m.applyCapability(tea.CapabilityMsg{Content: nerdReply})
	if got := bandItem(m, "approval"); got != "✓" {
		t.Fatalf("positive reply without query changed the profile: %q", got)
	}
}

func TestGlyphLateReplyKeepsForcedProfileAcrossMachines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ setting, env, approval string }{
		{"ascii", "LANG=C.UTF-8", "A"},
		{"unicode", "LANG=C.UTF-8", "✓"},
		{"nerd", "LANG=C.UTF-8", "\U000f167a"},
		{"auto", "LC_ALL=POSIX", "A"},
		{"nerd", "TERM=linux", "A"},
		{"unicode", "TERM=dumb", "A"},
	} {
		m := probingKittyModel(t)
		m.screen.iconsSetting = tc.setting
		m.applyEnvMsg(tea.EnvMsg{tc.env, "KITTY_WINDOW_ID=1"})
		m.applyCapability(tea.CapabilityMsg{Content: nerdReply})
		m.applyCapability(tea.CapabilityMsg{Content: "Tc"})
		other := bandModel("/work/other")
		other.screen.iconsSetting = tc.setting
		copyTerminal(&other, &m)
		for _, current := range []*model{&m, &other} {
			if got := bandItem(*current, "approval"); got != tc.approval {
				t.Errorf("%s %s: late response yielded %q, want %q", tc.setting, tc.env, got, tc.approval)
			}
		}
	}
}

func TestGlyphStatusMarksDoNotInventOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ setting, working string }{{"unicode", "▪"}, {"nerd", "▪"}, {"ascii", "*"}} {
		s := screenState{iconsSetting: tc.setting}
		for word, want := range map[string]string{
			"Ready": ":", "Working": tc.working, "Waiting": "?", "Done": "+", "Failed": "x",
			"Declined": "-", "Stopped": "/", "Timed out": "~", "Offline": "!", "Unknown": "", "": "",
		} {
			if got := s.iconSet().statusMark(word); got != want {
				t.Errorf("%s %q: mark %q, want %q", tc.setting, word, got, want)
			}
		}
	}
}

func TestGlyphCompactHintsKeepWholeActions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ setting, separator, arrows string }{
		{"auto", " · ", "↑/↓"}, {"unicode", " · ", "↑/↓"}, {"nerd", " · ", "↑/↓"}, {"ascii", " : ", "Up/Down"},
	} {
		for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
			s := screenState{iconsSetting: tc.setting, method: method}
			for width := 2; width <= 60; width++ {
				s.width = width
				checkGlyphHintBudget(t, &s, tc.separator, tc.arrows)
			}
		}
	}
}

func checkGlyphHintBudget(t *testing.T, s *screenState, sep, arrows string) {
	t.Helper()
	const escape, primary = "Esc clear filter", "Enter 選択"
	got := s.compactHint("↑/↓ move · " + primary + " · " + escape)
	budget := s.width - 1
	if cells := s.method.StringWidth(got); cells > budget {
		t.Fatalf("%s: %q uses %d cells, budget %d", s.iconsSetting, got, cells, budget)
	}
	if budget < len(escape) {
		if got != "" {
			t.Fatalf("%s: partial Esc action in %d cells: %q", s.iconsSetting, budget, got)
		}
		return
	}
	both := escape + sep + primary
	all := escape + sep + arrows + " move" + sep + primary
	if !slices.Contains([]string{escape, both, all, escape + sep + arrows + " move"}, got) {
		t.Fatalf("%s: split or mistranslated action in %d cells: %q", s.iconsSetting, budget, got)
	}
	if budget >= s.method.StringWidth(both) && !strings.Contains(got, primary) {
		t.Fatalf("%s: lost primary in %d cells: %q", s.iconsSetting, budget, got)
	}
	if budget >= s.method.StringWidth(all)+3 && got != all {
		t.Fatalf("%s: omitted navigation with rail room in %d cells: %q", s.iconsSetting, budget, got)
	}
}

func TestGlyphCompactFooterPrioritizesCompletionAndAuto(t *testing.T) {
	t.Parallel()
	s := screenState{iconsSetting: "ascii", width: 40}
	for _, tc := range []struct{ hint, primary string }{
		{"Esc close · ↑/↓ move · Tab complete", "Tab complete"},
		{"↑/↓ choose · Space toggle · r reconnect · Esc close", "Space toggle"},
		{"Ctrl+T auto · ↑/↓ move · Enter select · Esc close", "Ctrl+T auto : Enter select"},
		{"←/→ value · Esc close", "Left/Right value"},
	} {
		line := s.compactHint(tc.hint)
		if !strings.HasPrefix(line, "Esc close : ") || !strings.Contains(line, tc.primary) || s.cells(line) > 39 {
			t.Errorf("40-column ASCII footer lost %q: %q", tc.primary, line)
		}
	}
}
