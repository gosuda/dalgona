package tui

import (
	"bytes"
	"image/png"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *model) commitWelcome() {
	if _, printed := m.out.printed["welcome"]; printed {
		return
	}
	m.commit("welcome", m.welcomeLines(m.thread.modelName))
	if m.screen.imgProto == "" || m.out.started || len(m.out.pending) != 1 {
		return
	}
	data := brandCandyPNG(m.conn.product, m.candyState(), m.screen.dockTheme())
	if img, err := png.Decode(bytes.NewReader(data)); err == nil {
		m.out.welcomeMark = img
	}
}

func (m model) placeWelcomeMark(view *tea.View) {
	img := m.out.welcomeMark
	if img == nil || len(m.out.pending) != 0 || m.machines != nil {
		return
	}
	cells := m.screen.imageSupport
	cellHeight := cells.CellHeight
	if cellHeight <= 0 {
		cellHeight = 20
	}
	const pixels = 40
	rows := 1 + (pixels-1)/cellHeight
	cols, rows := cells.ImageSize(img, 0, rows)
	if cols >= m.screen.width || rows+lineCount(view.Content) >= m.screen.height {
		return
	}
	view.Content = strings.Repeat("\n", rows) + view.Content
	view.Images = []tea.Image{{Image: img, Width: cols, Height: rows}}
	if view.Cursor != nil {
		view.Cursor.Y += rows
	}
}
