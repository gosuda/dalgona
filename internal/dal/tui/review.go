package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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

type reviewImageMsg struct {
	gen uint64
}

type reviewContent struct {
	lines       []string
	rawImage    bool
	kittyUpload string
	kittyID     uint32
	kittyGen    uint64
	itermSeq    string
}

type reviewState struct {
	entryKey    string
	index       int
	text        string
	lines       []string
	rawImage    bool
	kittyUpload string
	kittyID     uint32
	kittyGen    uint64
	itermSeq    string
	itermGen    uint64
	itermDirty  bool
	width       int
	height      int
	top         reviewPos
	wrapped     map[int][]string
	wrapOrder   []int
	wrapKey     string
	wrapWidth   int
	wrapMethod  ansi.Method
	live        *entry
	decision    *approvalProof
	calls       []entry
}

func (r *reviewState) markItermDirty() {
	if r == nil {
		return
	}
	r.itermGen++
	r.itermDirty = r.rawImage && r.itermSeq != ""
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
		if m.live.topology != nil {
			_ = m.openTopologyReview()
			return
		}
		m.noticef("nothing to review yet")
		return
	}
	m.review = &reviewState{live: live}
	if len(m.approvals) > 0 && m.approvals[0].card == nil {
		m.review.decision = m.approvalProof(m.approvals[0])
	}
	m.openCallEntries(live)
	m.setReviewEntry(len(m.reviewEntries()) - 1)
}

func (m *model) openCallEntries(live *entry) {
	if live == nil || !strings.HasPrefix(live.key, "item:") {
		return
	}
	m.review.live = nil
	for i := range m.live.items {
		item := &m.live.items[i]
		if isToolItem(item.Item) && itemKey(m.thread.id, item.turnID, item.ID) != live.key {
			m.review.calls = append(m.review.calls, m.liveToolEntry(item))
		}
	}
	m.review.calls = append(m.review.calls, *live)
}

func (m *model) closeReview() {
	if m.review == nil {
		return
	}
	m.review = nil
}

func (m *model) liveEntry() *entry {
	if len(m.approvals) > 0 {
		open := m.approvals[0]
		snapshot := newEntry("approval:"+open.itemID, m.approvalLines(open, true))
		return &snapshot
	}
	if m.settings != nil {
		row := m.focusedRow()
		value := m.settingValue(row)
		if row.key == sandboxRootsKey {
			value = strings.ReplaceAll(m.settings.preview[row.key], "\x00", "\n")
		}
		snapshot := newEntry("settings:"+row.key, []string{row.label, value})
		return &snapshot
	}
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if isAdvisorItem(m.live.items[i].Item) {
			continue
		}
		live := &m.live.items[i]
		if isToolItem(live.Item) {
			snapshot := m.liveToolEntry(live)
			return &snapshot
		}
		item := sanitizeItem(live.snapshot())
		snapshot := newEntry("live:"+item.ID, m.withAttachments(item, m.renderSettled(item, live.children, verbosityFull)))
		return &snapshot
	}
	return nil
}

func (m *model) liveToolEntry(live *liveItem) entry {
	key := itemKey(m.thread.id, live.turnID, live.ID)
	item := live.snapshot()
	if isAskItem(item) {
		return newEntry(key, m.renderRow(m.askRow(key, item)))
	}
	return newEntry(key, m.withAttachments(item, m.renderSettled(item, live.children, verbosityFull)))
}

func (m *model) refreshToolReview(live *liveItem) {
	r := m.review
	if r == nil || len(r.calls) == 0 {
		return
	}
	key := itemKey(m.thread.id, live.turnID, live.ID)
	for i := range r.calls {
		if r.calls[i].key != key {
			continue
		}
		r.calls[i] = m.liveToolEntry(live)
		if r.entryKey == key {
			m.fitReview()
		}
		return
	}
}

func (m *model) settleReviewEntry(key string) {
	r := m.review
	r.calls = slices.DeleteFunc(r.calls, func(e entry) bool { return e.key == key })
	if r.index >= len(m.out.entries)-1 || len(m.out.entries) == maxReviewEntries {
		m.fitReview()
	}
}

func (m *model) reviewEntries() []entry {
	if m.review == nil {
		return m.out.entries
	}
	if m.review.live != nil {
		return append(slices.Clone(m.out.entries), *m.review.live)
	}
	if len(m.review.calls) != 0 {
		return slices.Concat(m.out.entries, m.review.calls)
	}
	return m.out.entries
}

func (m *model) setReviewEntry(index int) {
	r := m.review
	entries := m.reviewEntries()
	next := min(max(index, 0), len(entries)-1)
	nextKey := entries[next].key
	switched := r.lines == nil || nextKey != r.entryKey
	r.index = next
	r.entryKey = nextKey
	r.top = reviewPos{}
	if atEnd := m.fitReview(); atEnd {
		m.finishApprovalReview()
	}
	if switched && r.rawImage && r.itermSeq != "" {
		r.markItermDirty()
	}
}

func (m *model) fitReview() bool {
	r := m.review
	entries := m.reviewEntries()
	if r == nil || len(entries) == 0 {
		return false
	}
	if r.entryKey != "" {
		if idx := slices.IndexFunc(entries, func(e entry) bool { return e.key == r.entryKey }); idx >= 0 {
			r.index = idx
		} else if entries[0].key == droppedEntryKey {
			r.index = 0
			r.top = reviewPos{}
		}
	}
	r.index = min(max(r.index, 0), len(entries)-1)
	r.entryKey = entries[r.index].key
	m.syncReviewEntry(entries[r.index])
	r.width, r.height = terminalWidth(m.screen.width), reviewBodyRows(m.screen.height)
	r.top.line = min(r.top.line, max(0, len(r.lines)-1))
	return r.clampTop(&m.screen)
}

func (m *model) syncReviewEntry(e entry) {
	r := m.review
	content := reviewEntryContent(e)
	text := strings.Join(content.lines, "\n")
	if r.contentChanged(e.key, text, content) {
		r.entryKey = e.key
		r.text, r.lines = text, content.lines
		r.rawImage, r.kittyUpload, r.kittyID, r.kittyGen, r.itermSeq = content.rawImage, content.kittyUpload, content.kittyID, content.kittyGen, content.itermSeq
		r.resetWrapCache()
		r.markItermDirty()
	}
	if content.rawImage && e.diagram != nil {
		m.trackKittyID(e.diagram.kittyID)
	}
}

func (r *reviewState) contentChanged(key, text string, content reviewContent) bool {
	return r.lines == nil || key != r.entryKey || text != r.text || r.rawImage != content.rawImage ||
		r.kittyUpload != content.kittyUpload || r.kittyID != content.kittyID || r.kittyGen != content.kittyGen || r.itermSeq != content.itermSeq
}

func (r *reviewState) resetWrapCache() {
	clear(r.wrapped)
	r.wrapOrder = r.wrapOrder[:0]
	r.wrapKey = r.entryKey
}

func reviewEntryContent(e entry) reviewContent {
	if e.diagram != nil {
		lines := e.diagram.currentLines()
		if len(lines) == 0 {
			lines = []string{""}
		}
		if e.diagram.isImage() {
			return reviewContent{
				lines:       lines,
				rawImage:    true,
				kittyUpload: e.diagram.kittyUpload,
				kittyID:     e.diagram.kittyID,
				kittyGen:    e.diagram.kittyGen,
				itermSeq:    e.diagram.itermSeq,
			}
		}
		return reviewContent{lines: lines}
	}
	return reviewContent{lines: strings.Split(e.text, "\n")}
}

func (m model) reviewVisible() bool {
	return m.review != nil && m.machines == nil && m.out.started && !m.out.printing && !m.leaving
}

func (m *model) takeReviewImage() tea.Cmd {
	if !m.reviewVisible() {
		return nil
	}
	r := m.review
	var cmds []tea.Cmd
	if r.rawImage && r.kittyUpload != "" {
		key := kittyUploadKey{id: r.kittyID, gen: r.kittyGen}
		if !m.hasKittyUpload(key) {
			m.recordKittyUpload(key)
			cmds = append(cmds, tea.Raw(r.kittyUpload))
		}
	}
	if r.itermDirty && r.rawImage && r.itermSeq != "" {
		r.itermDirty = false
		gen := r.itermGen
		cmds = append(cmds, tea.Tick(settleDelay, func(time.Time) tea.Msg { return reviewImageMsg{gen: gen} }))
	}
	return tea.Batch(cmds...)
}

func (m *model) emitReviewImage(msg reviewImageMsg) tea.Cmd {
	if !m.reviewVisible() {
		return nil
	}
	r := m.review
	if r.itermGen != msg.gen || !r.rawImage || r.itermSeq == "" {
		return nil
	}
	seq := fitItermSequence(r.itermSeq, r.width, r.height)
	return tea.Raw(positionReviewIterm(seq, m.screen.height))
}

func positionReviewIterm(seq string, screenHeight int) string {
	row := 1
	if screenHeight >= reviewHeadMinHeight {
		row = 2
	}
	return ansi.SaveCursor + "\x1b[" + strconv.Itoa(row) + ";1H" + seq + ansi.RestoreCursor
}

func fitItermSequence(seq string, maxCols, maxRows int) string {
	head, payload, ok := strings.Cut(seq, ":")
	if !ok || maxCols < 1 || maxRows < 1 {
		return seq
	}
	prefix, w, h := parseItermDims(head)
	if w < 1 || h < 1 {
		return seq
	}
	if w <= maxCols && h <= maxRows {
		return seq
	}
	return prefix + ";width=" + strconv.Itoa(min(w, maxCols)) +
		";height=" + strconv.Itoa(min(h, maxRows)) + ":" + payload
}

func parseItermDims(head string) (string, int, int) {
	prefix, dims, ok := strings.Cut(head, ";width=")
	if !ok {
		return "", 0, 0
	}
	wStr, hStr, ok := strings.Cut(dims, ";height=")
	if !ok {
		return "", 0, 0
	}
	w, errW := strconv.Atoi(wStr)
	h, errH := strconv.Atoi(hStr)
	if errW != nil || errH != nil {
		return "", 0, 0
	}
	return prefix, w, h
}

func (r *reviewState) rowsAt(s *screenState, line int) []string {
	if r.rawImage {
		return []string{r.lines[line]}
	}
	if r.wrapped == nil || r.wrapKey != r.entryKey || r.wrapWidth != r.width || r.wrapMethod != s.method {
		r.wrapped = make(map[int][]string, reviewWrapLines)
		r.wrapOrder = make([]int, 0, reviewWrapLines)
		r.wrapKey, r.wrapWidth, r.wrapMethod = r.entryKey, r.width, s.method
	}
	if rows, ok := r.wrapped[line]; ok {
		return rows
	}
	if len(r.wrapOrder) >= reviewWrapLines {
		delete(r.wrapped, r.wrapOrder[0])
		copy(r.wrapOrder, r.wrapOrder[1:])
		r.wrapOrder = r.wrapOrder[:len(r.wrapOrder)-1]
	}
	rows := s.wrap(r.lines[line], r.width)
	r.wrapped[line] = rows
	r.wrapOrder = append(r.wrapOrder, line)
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

func (r *reviewState) clampTop(s *screenState) bool {
	r.top.row = min(r.top.row, len(r.rowsAt(s, r.top.line))-1)
	bottom := r.bottom(s)
	if r.top.after(bottom) {
		r.top = bottom
	}
	return r.top == bottom
}

func (r *reviewState) scroll(s *screenState, n int) bool {
	step := r.next
	if n < 0 {
		step, n = r.prev, -n
	}
	for moved := true; moved && n > 0; n-- {
		r.top, moved = step(s, r.top)
	}
	return r.clampTop(s)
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

const (
	reviewFooter        = "↑/↓ scroll · [/] entries · Esc close"
	reviewDiagramFooter = "↑/↓ scroll · [/] entries · m mode · Esc close"
)

func (m *model) reviewView() string {
	r := m.review
	entries := m.reviewEntries()
	width := terminalWidth(m.screen.width)
	current := entries[r.index]
	head := m.reviewHeader(current, r.index+1, len(entries))
	body := r.view(&m.screen)
	if !r.rawImage {
		body = m.screen.emit(body)
	}
	rows := []string{body}
	if m.screen.height >= reviewHeadMinHeight {
		rows = slices.Insert(rows, 0, m.screen.emit(m.screen.theme.paint(roleText, m.screen.fit(head, width))))
	}
	if m.screen.height >= reviewFootMinHeight {
		footer := reviewFooter
		if current.diagram != nil {
			footer = reviewDiagramFooter
		}
		pos := ""
		if len(r.lines) > 0 {
			pos = fmt.Sprintf("%d/%d", r.top.line+1, len(r.lines))
		}
		rows = append(rows, m.screen.emit(m.screen.theme.paint(roleDim, alignFooterMeta(&m.screen, m.iconSet().hint(footer), pos, width))))
	}
	return strings.Join(rows, "\n")
}

func (m *model) reviewHeader(current entry, pos, total int) string {
	title := cmp.Or(m.screen.fit(current.title, reviewTitleCells), "row")
	sep := m.iconSet().separator
	head := "Review" + sep + title + sep + fmt.Sprintf("%d/%d", pos, total)
	if current.diagram != nil {
		head += sep + current.diagram.mode.label()
	}
	if n := len(m.out.pending) + m.heldLines(); n > 0 {
		head += sep + fmt.Sprintf("%d waiting", n)
	}
	return head
}

func (m *model) cycleReviewDiagramMode() {
	r := m.review
	if r == nil {
		return
	}
	var diag *diagramEntry
	switch {
	case r.index >= 0 && r.index < len(m.out.entries):
		diag = m.out.entries[r.index].diagram
	case r.live != nil && r.index == len(m.out.entries):
		diag = r.live.diagram
	}
	if diag != nil && diag.cycleMode() {
		r.top = reviewPos{}
		m.fitReview()
	}
}

func (m *model) finishApprovalReview() {
	r := m.review
	if r.decision == nil || len(m.approvals) == 0 || r.entryKey != r.live.key {
		return
	}
	if !m.reviewVisible() || m.screen.width == 0 || m.screen.height == 0 {
		return
	}
	open := &m.approvals[0]
	if m.matchesApproval(r.decision, *open) {
		open.reviewed = r.decision
	}
}

func (m *model) reviewKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "esc", "q", "ctrl+o":
		m.closeReview()
	case "[":
		m.setReviewEntry(m.review.index - 1)
	case "]":
		m.setReviewEntry(m.review.index + 1)
	case "m":
		m.cycleReviewDiagramMode()
	case "home", "g":
		m.review.top = reviewPos{}
	case "end", "G":
		m.review.top = m.review.bottom(&m.screen)
		m.finishApprovalReview()
	default:
		m.scrollReview(msg)
	}
}

func (m *model) scrollReview(msg tea.Msg) {
	r := m.review
	if r == nil {
		return
	}
	var delta int
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		delta = reviewKeyRows(msg.String(), r.height)
	case tea.MouseWheelMsg:
		delta = reviewWheelScroll(msg)
	}
	if delta == 0 {
		return
	}
	if atEnd := r.scroll(&m.screen, delta); atEnd && delta > 0 {
		m.finishApprovalReview()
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
