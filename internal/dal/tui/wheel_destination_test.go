package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestWheelCannotSelectOverflowCue(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 100
	for _, count := range []int{30, 1, 3, 7, 10, 11, 19} {
		m.list = longList(count)
		m.list.kind = "model"
		for slots := 10; slots >= 1; slots-- {
			m.screen.height = slots + 6
			for start := max(0, count-slots); start >= 0; start-- {
				checkWheelDestination(t, &m, start, slots)
			}
		}
	}
}

func checkWheelDestination(t *testing.T, m *model, start, slots int) {
	t.Helper()
	count := len(m.list.items)
	bottom := max(0, count-slots)
	last := func(top int) int {
		if top < bottom && slots > 1 {
			return top + slots - 2
		}
		return min(count, top+slots) - 1
	}
	for _, cursor := range []int{last(start), start} {
		for _, delta := range []int{-3, 3} {
			button := tea.MouseWheelUp
			if delta > 0 {
				button = tea.MouseWheelDown
			}
			m.list.scroll, m.list.cursor = start, cursor
			m.wheelList(tea.MouseWheelMsg{Button: button})
			top := min(bottom, max(0, start+delta))
			want := min(last(top), max(top, cursor))
			if m.list.scroll != top || m.list.cursor != want {
				t.Fatalf("count=%d slots=%d start=%d cursor=%d delta=%d: got (%d,%d), want (%d,%d)", count, slots, start, cursor, delta, m.list.scroll, m.list.cursor, top, want)
			}
		}
	}
}
