package tui

import (
	json "encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func longList(n int) *listPanel {
	items := make([]listItem, n)
	for i := range items {
		items[i] = listItem{id: fmt.Sprint(i), label: fmt.Sprintf("item %03d", i)}
	}
	return &listPanel{kind: "resume", title: "Resume a thread", items: items, efforts: map[string]effortPick{}}
}

func assertMouseMode(t *testing.T, m model, want tea.MouseMode, when string) {
	t.Helper()
	if got := m.View().MouseMode; got != want {
		t.Fatalf("%s: mouse mode %v, want %v", when, got, want)
	}
}

func TestMouseCaptureToggle(t *testing.T) {
	t.Parallel()
	m := newTestModel(&fakeCaller{}, Options{})
	m.openList(longList(10))
	assertMouseMode(t, m, tea.MouseModeNone, "native by default")
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	assertMouseMode(t, m, tea.MouseModeCellMotion, "enabled")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertMouseMode(t, m, tea.MouseModeCellMotion, "composer")
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	assertMouseMode(t, m, tea.MouseModeNone, "disabled")
}

func TestWheelScrollsPicker(t *testing.T) {
	t.Parallel()
	m := newTestModel(&fakeCaller{}, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.openList(longList(300))
	m.mouseEnabled = true
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: 15})
	view := m.View().Content
	if !strings.Contains(view, "item 003") || strings.Contains(view, "item 000") {
		t.Fatalf("wheel down did not move the window three rows:\n%s", view)
	}
	if m.list.cursor != 3 {
		t.Fatalf("cursor = %d, want 3, the nearest visible row", m.list.cursor)
	}
}

func TestClickSelectsNothing(t *testing.T) {
	t.Parallel()
	m := newTestModel(&fakeCaller{}, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.openList(longList(300))
	m.mouseEnabled = true
	before := *m.list
	m, _ = drive(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 2, Y: 3})
	if m.list.cursor != before.cursor {
		t.Fatalf("click moved the cursor from %d to %d", before.cursor, m.list.cursor)
	}
	if !strings.Contains(m.View().Content, "item 000") {
		t.Fatal("click moved the window")
	}
}

func TestWheelScrollsReview(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 300)
	m.mouseEnabled = true
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m = rawUpdate(t, m, press('g', 0, "g"))
	if got := m.review.top; got != (reviewPos{}) {
		t.Fatalf("review top after g = %+v, want the first row", got)
	}
	top := m.View().Content
	m = rawUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if down := m.review.top; down != (reviewPos{line: reviewWheelRows}) {
		t.Fatalf("review top after wheel down = %+v, want three rows below the first row", down)
	}
	if m.View().Content == top {
		t.Fatal("wheel down left the review rows unchanged")
	}
	m = rawUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if got := m.review.top; got != (reviewPos{}) {
		t.Fatalf("review top after wheel up = %+v, want the first row", got)
	}
	if m.View().Content != top {
		t.Fatal("wheel up did not return the review to its first rows")
	}
}

func TestNativeModeIgnoresWheel(t *testing.T) {
	t.Parallel()
	sized := func() model {
		m := newTestModel(&fakeCaller{}, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		return m
	}
	command := strings.TrimSuffix(strings.Repeat("echo a long line of the command\n", 12), "\n")
	request, err := json.Marshal(map[string]any{"threadId": "t1", "turnId": "turn-1", "itemId": "c1", "startedAtMs": 1, "command": command, "reason": "verify"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		open  func() model
		check func(*testing.T, model)
	}{
		{"settings", func() model { return openSettingsPanel(t, sized(), "on-request") }, func(t *testing.T, m model) {
			if m.settings == nil || m.settings.focus != 0 {
				t.Fatalf("settings after the wheel = %#v, want the panel open on its first row", m.settings)
			}
		}},
		{"approval", func() model {
			m, _ := drive(t, sized(), serverRequestMsg{method: "item/commandExecution/requestApproval", answer: make(chan requestAnswer, 1), params: request})
			return m
		}, func(t *testing.T, m model) {
			if len(m.approvals) != 1 || m.approvals[0].scroll != 0 {
				t.Fatalf("approvals after the wheel = %#v, want one card at its first row", m.approvals)
			}
		}},
		{"confirm", func() model {
			m := sized()
			m.thread.id = "t1"
			m.openRevert("turn-9", "work")
			return armModel(m)
		}, func(t *testing.T, m model) {
			if m.confirm == nil || m.confirm.scroll != 0 {
				t.Fatalf("confirm after the wheel = %#v, want it open at its first row", m.confirm)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertWheelIgnored(t, tc.open(), tc.check)
		})
	}
}

func assertWheelIgnored(t *testing.T, m model, check func(*testing.T, model)) {
	t.Helper()
	before := m.View().Content
	for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelDown, tea.MouseWheelUp} {
		var command tea.Cmd
		m, command = drive(t, m, tea.MouseWheelMsg{Button: button})
		if command != nil {
			t.Fatal("the wheel produced a command")
		}
		check(t, m)
		if got := m.View().Content; got != before {
			t.Fatalf("the wheel changed the panel:\nbefore:\n%s\nafter:\n%s", before, got)
		}
	}
}
