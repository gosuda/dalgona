package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestWelcomeMarkUsesOnlyReservedCells(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		proto string
		width int
		cols  int
	}{
		{"kitty", 80, 5},
		{"iterm", 80, 5},
		{"", 80, 0},
		{"kitty", 5, 0},
	} {
		m := newModel(nil, Options{Cwd: "/work"}, nil)
		m.conn.product = "dalgona"
		m.screen.imgProto = tc.proto
		m.screen.width, m.screen.height = tc.width, 24
		m.screen.imageSupport = tea.ImageSupportMsg{CellWidth: 8, CellHeight: 20}
		m.commitWelcome()
		m.out.pending = nil
		m.out.started = true
		view := m.View()
		if tc.cols == 0 {
			if len(view.Images) != 0 {
				t.Fatalf("unexpected mark at %d columns on %q", tc.width, tc.proto)
			}
			continue
		}
		assertMarkBox(t, view, tc.cols)
		m.resizeTerminal(tea.WindowSizeMsg{Width: 78, Height: 24})
		if len(m.View().Images) != 0 {
			t.Fatal("mark survived resize")
		}
	}
}

func assertMarkBox(t *testing.T, view tea.View, cols int) {
	t.Helper()
	if len(view.Images) != 1 || !strings.HasPrefix(view.Content, "\n\n") {
		t.Fatalf("missing reserved mark rows")
	}
	img := view.Images[0]
	if img.X != 0 || img.Y != 0 || img.Width != cols || img.Height != 2 || view.Cursor.Y < 2 {
		t.Fatalf("mark box %+v, cursor %v", img, view.Cursor)
	}
}
