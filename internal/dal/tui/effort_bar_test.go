package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func barPicker(t *testing.T, columns int, levels string) model {
	t.Helper()
	entry := rpc.Model{ID: "provider/model", DefaultReasoningEffort: "medium"}
	for level := range strings.FieldsSeq(levels) {
		entry.SupportedReasoningEfforts = append(entry.SupportedReasoningEfforts, rpc.ReasoningEffortOption{ReasoningEffort: level})
	}
	m := newTestModel(&fakeCaller{}, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: columns, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "models", value: &rpc.ModelListResponse{Data: []rpc.Model{entry}}})
	return m
}

func TestEffortBarRows(t *testing.T) {
	t.Parallel()
	for _, columns := range []int{80, 40} {
		for _, tc := range []struct{ levels, wide, narrow string }{
			{"minimal low auto medium high xhigh", "--o--o--*--o--o medium", "< medium >"},
			{"low medium high", "--o--*--o medium", "< medium >"},
			{"medium", "medium", "medium"},
			{"medium auto", "medium", "medium"},
		} {
			m := barPicker(t, columns, tc.levels)
			view := dockText(m)
			t.Logf("%d columns, %s:\n%s", columns, tc.levels, view)
			want := tc.wide
			if columns == 40 {
				want = tc.narrow
			}
			assertContains(t, view, want, "Enter select", "Esc close")
			if strings.Contains(view, "Ctrl+T auto") != strings.Contains(tc.levels, "auto") || strings.Contains(view, "--*") != strings.Contains(want, "--*") {
				t.Errorf("wrong stops or shortcut: %s", view)
			}
		}
	}
}

func TestEffortBarFilterArrows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ levels, filter string }{
		{"", "pro"},
		{"medium", "pro"},
		{"medium auto", "pro"},
		{"low medium", "zzz"},
	} {
		m := barPicker(t, 80, tc.levels)
		m.input.field.text = []rune(tc.filter)
		if tc.levels == "medium auto" {
			m, _ = drive(t, m, press('t', tea.ModCtrl, ""))
			if m.list.efforts["provider/model"].current != "auto" {
				t.Fatal("Ctrl+T did not select auto")
			}
		}
		for key, want := range map[rune]int{tea.KeyLeft: 0, tea.KeyRight: 2} {
			m.input.field.cursor = 1
			msg := press(key, 0, "")
			m, _ = drive(t, m, msg)
			if got := m.input.field.cursor; got != want {
				t.Errorf("%q filter %q: %s moved caret to %d, want %d", tc.levels, tc.filter, msg.String(), got, want)
			}
		}
		if tc.levels == "medium auto" && m.list.efforts["provider/model"].current != "auto" {
			t.Error("filter arrows changed auto")
		}
	}
}

func TestEffortBarKeys(t *testing.T) {
	t.Parallel()
	m := barPicker(t, 80, "low auto medium high")
	for _, step := range []struct {
		key  tea.KeyPressMsg
		want string
	}{
		{press(tea.KeyTab, 0, ""), "medium"},
		{press(tea.KeyTab, tea.ModShift, ""), "medium"},
		{press(tea.KeyLeft, 0, ""), "low"},
		{press(tea.KeyLeft, 0, ""), "low"},
		{press(tea.KeyRight, 0, ""), "medium"},
		{press(tea.KeyRight, 0, ""), "high"},
		{press(tea.KeyRight, 0, ""), "high"},
		{press('t', tea.ModCtrl, ""), "auto"},
		{press('t', tea.ModCtrl, ""), "high"},
		{press('t', tea.ModCtrl, ""), "auto"},
	} {
		m, _ = drive(t, m, step.key)
		if got := m.list.efforts["provider/model"].current; got != step.want {
			t.Fatalf("%s selected %q, want %q", step.key.String(), got, step.want)
		}
	}
	assertContains(t, dockText(m), "--o--o--o * auto")
	m.screen.iconsSetting = "nerd"
	assertContains(t, dockText(m), "⎯⎯o⎯⎯o⎯⎯o ⬤ auto")
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if params := m.promptStart(nil); params.Model != "provider/model" || params.Effort != "auto" {
		t.Fatalf("turn/start model %q effort %q", params.Model, params.Effort)
	}
}
