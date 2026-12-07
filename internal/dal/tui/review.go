package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	reviewTitleCells    = 40
	reviewHeadMinHeight = 3
	reviewFootMinHeight = 4
	reviewWheelRows     = 3
	reviewWrapLines     = 256
)

type reviewPos struct {
	line int
	row  int
}

func (p reviewPos) after(q reviewPos) bool {
	return p.line > q.line || p.line == q.line && p.row > q.row
}

type reviewState struct {
	index      int
	text       string
	lines      []string
	width      int
	height     int
	top        reviewPos
	wrapped    map[int][]string
	wrapWidth  int
	wrapMethod ansi.Method
	live       *entry
}

func (m *model) openReview() {
	if m.review != nil {
		return
	}
	if m.confirm != nil && len(m.approvals) == 0 {
		m.openConfirmReview()
		return
	}
	live := m.liveEntry()
	if live == nil && len(m.out.entries) == 0 {
		m.noticef("nothing to review yet")
		return
	}
	m.review = &reviewState{live: live}
	m.setReviewEntry(len(m.reviewEntries()) - 1)
}

func (m *model) closeReview() {
	m.review = nil
}

func (m *model) liveEntry() *entry {
	if len(m.approvals) > 0 {
		open := m.approvals[0]
		snapshot := newEntry("approval:"+open.itemID, m.approvalLines(open))
		return &snapshot
	}
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if isAdvisorItem(m.live.items[i].Item) {
			continue
		}
		item := m.live.items[i].snapshot()
		snapshot := newEntry("live:"+item.ID, m.renderItem(item, verbosityHigh))
		return &snapshot
	}
	return nil
}

func (m *model) reviewEntries() []entry {
	if m.review == nil || m.review.live == nil {
		return m.out.entries
	}
	return append(slices.Clone(m.out.entries), *m.review.live)
}

func (m *model) setReviewEntry(index int) {
	r := m.review
	entries := m.reviewEntries()
	r.index = min(max(index, 0), len(entries)-1)
	r.top = reviewPos{}
	m.fitReview()
}

func (m *model) fitReview() {
	r := m.review
	entries := m.reviewEntries()
	if r == nil || len(entries) == 0 {
		return
	}
	r.index = min(r.index, len(entries)-1)
	if text := entries[r.index].text; r.lines == nil || text != r.text {
		r.text, r.lines = text, strings.Split(text, "\n")
		clear(r.wrapped)
	}
	r.width, r.height = terminalWidth(m.screen.width), reviewBodyRows(m.screen.height)
	r.top.line = min(r.top.line, len(r.lines)-1)
	r.clampTop(&m.screen)
}

func (r *reviewState) rowsAt(s *screenState, line int) []string {
	if r.wrapped == nil || len(r.wrapped) >= reviewWrapLines || r.wrapWidth != r.width || r.wrapMethod != s.method {
		r.wrapped = make(map[int][]string, reviewWrapLines)
		r.wrapWidth, r.wrapMethod = r.width, s.method
	}
	rows, ok := r.wrapped[line]
	if !ok {
		rows = s.wrap(r.lines[line], r.width)
		r.wrapped[line] = rows
	}
	return rows
}

func (r *reviewState) next(s *screenState, p reviewPos) (reviewPos, bool) {
	switch {
	case p.row+1 < len(r.rowsAt(s, p.line)):
		return reviewPos{line: p.line, row: p.row + 1}, true
	case p.line+1 < len(r.lines):
		return reviewPos{line: p.line + 1}, true
	}
	return p, false
}

func (r *reviewState) prev(s *screenState, p reviewPos) (reviewPos, bool) {
	switch {
	case p.row > 0:
		return reviewPos{line: p.line, row: p.row - 1}, true
	case p.line > 0:
		return reviewPos{line: p.line - 1, row: len(r.rowsAt(s, p.line-1)) - 1}, true
	}
	return p, false
}

func (r *reviewState) bottom(s *screenState) reviewPos {
	last := len(r.lines) - 1
	p := reviewPos{line: last, row: len(r.rowsAt(s, last)) - 1}
	for moved, n := true, 1; moved && n < r.height; n++ {
		p, moved = r.prev(s, p)
	}
	return p
}

func (r *reviewState) clampTop(s *screenState) {
	r.top.row = min(r.top.row, len(r.rowsAt(s, r.top.line))-1)
	if bottom := r.bottom(s); r.top.after(bottom) {
		r.top = bottom
	}
}

func (r *reviewState) scroll(s *screenState, n int) {
	step := r.next
	if n < 0 {
		step, n = r.prev, -n
	}
	for moved := true; moved && n > 0; n-- {
		r.top, moved = step(s, r.top)
	}
	r.clampTop(s)
}

func (r *reviewState) view(s *screenState) string {
	if r.width <= 0 {
		return ""
	}
	rows := make([]string, 0, r.height)
	for line, row := r.top.line, r.top.row; line < len(r.lines) && len(rows) < r.height; line, row = line+1, 0 {
		wrapped := r.rowsAt(s, line)
		rows = append(rows, wrapped[row:min(len(wrapped), row+r.height-len(rows))]...)
	}
	for len(rows) < r.height {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}

func reviewBodyRows(height int) int {
	return max(1, height-3)
}

const reviewFooter = "↑/↓ scroll · [/] entries · Esc close"

func (m *model) reviewView() string {
	r := m.review
	entries := m.reviewEntries()
	width := terminalWidth(m.screen.width)
	title := cmp.Or(m.screen.fit(entries[r.index].title, reviewTitleCells), "row")
	head := fmt.Sprintf("Review · %s · %d/%d", title, r.index+1, len(entries))
	if n := len(m.out.pending) + m.heldLines(); n > 0 {
		head += fmt.Sprintf(" · %d waiting", n)
	}
	rows := []string{r.view(&m.screen)}
	if m.screen.height >= reviewHeadMinHeight {
		rows = slices.Insert(rows, 0, m.screen.theme.paint(roleText, m.screen.fit(head, width)))
	}
	if m.screen.height >= reviewFootMinHeight {
		rows = append(rows, m.screen.theme.paint(roleDim, m.screen.fit(reviewFooter, width)))
	}
	return strings.Join(rows, "\n")
}

func (m *model) reviewKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "esc", "q", "ctrl+o":
		m.closeReview()
	case "[":
		m.setReviewEntry(m.review.index - 1)
	case "]":
		m.setReviewEntry(m.review.index + 1)
	case "home", "g":
		m.review.top = reviewPos{}
	case "end", "G":
		m.review.top = m.review.bottom(&m.screen)
	default:
		m.scrollReview(msg)
	}
}

func (m *model) scrollReview(msg tea.Msg) {
	r := m.review
	if r == nil {
		return
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		r.scroll(&m.screen, reviewKeyRows(msg.String(), r.height))
	case tea.MouseWheelMsg:
		r.scroll(&m.screen, reviewWheelScroll(msg))
	}
}

func reviewKeyRows(key string, page int) int {
	switch key {
	case "up", "k":
		return -1
	case "down", "j":
		return 1
	case "pgup":
		return -page
	case "pgdown":
		return page
	}
	return 0
}

func reviewWheelScroll(msg tea.MouseWheelMsg) int {
	switch {
	case msg.Mod.Contains(tea.ModShift):
		return 0
	case msg.Button == tea.MouseWheelDown:
		return reviewWheelRows
	case msg.Button == tea.MouseWheelUp:
		return -reviewWheelRows
	}
	return 0
}
