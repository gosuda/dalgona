package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type mouseChoice struct {
	popup   *completion
	login   *loginPanel
	answer  chan requestAnswer
	proof   *approvalProof
	confirm *confirmation
	armed   time.Time
	key     rune
	id      string
	index   int
	until   time.Time
}

type mouseIntent struct {
	kind  string
	index int
	key   rune
}

type hitSpan struct {
	y, left, right int
	intent         mouseIntent
}

type dockHits struct {
	top, height, width, panelWidth   int
	editorY, editorStart, editorRows int
	editorWidth, editorCaret         int
	panelY, panelRows                int
	spans                            []hitSpan
}

func (m model) mouseLayout() dockHits {
	if card := m.activeAsk(); m.machines == nil && card != nil && card.askWaiting(m.now()) {
		return dockHits{}
	}
	h := dockHits{height: m.screen.height, width: terminalWidth(m.screen.width), panelWidth: panelRowWidth(&m.screen)}
	m.screen.hits = &h
	lines, _, _ := m.dock()
	h.top = h.height - len(lines)
	h.editorY += h.top
	h.panelY += h.top
	return h
}

func (h *dockHits) band(s *screenState, group []segment, room int) {
	x := 0
	for _, seg := range group {
		end := x + s.cells(seg.text)
		if end <= room {
			h.spans = append(h.spans, hitSpan{-1, x, end, mouseIntent{kind: seg.id}})
		}
		x = end + 1
	}
}

func (p *panelView) target(s *screenState, index int) {
	if s.hits == nil {
		return
	}
	if p.targets == nil {
		p.targets = make(map[int]int)
	}
	p.targets[len(p.body)] = index
}

func (h *dockHits) panel(p panelView, start, count int) {
	if p.cursor < 0 {
		return
	}
	for i := range count {
		index := start + i
		if p.targets != nil {
			var ok bool
			index, ok = p.targets[index]
			if !ok {
				continue
			}
		}
		h.item(i+1, index)
	}
}

func (h *dockHits) item(row, index int) {
	h.spans = append(h.spans, hitSpan{row, 0, h.panelWidth, mouseIntent{kind: "item", index: index}})
}

var actionKeys = map[string]rune{"y": 'y', "a": 'a', "n": 'n', "Esc": tea.KeyEscape, "Enter": tea.KeyEnter, "Tab": tea.KeyTab, "Ctrl+O": 'o'}

func (h *dockHits) actions(s *screenState, lines, actions []string) {
	icons := s.iconSet()
	gap := s.cells(icons.separator)
	for i, hint := range actions {
		y := len(lines) - len(actions) + i
		line := ansi.Strip(hint)
		prefix, visible := strings.CutSuffix(ansi.Strip(lines[y]), line)
		if !visible {
			continue
		}
		x := s.cells(prefix)
		switch strings.TrimLeft(line, " ") {
		case "n decline " + approvalReviewKey, "Please wait " + approvalReviewKey:
			line = strings.TrimSuffix(line, " "+approvalReviewKey)
			left := x + s.cells(line) + 1
			h.spans = append(h.spans, hitSpan{y, left, left + len(approvalReviewKey), mouseIntent{kind: "decision", key: 'o'}})
		}
		for action := range strings.SplitSeq(line, icons.separator) {
			label := strings.TrimLeft(action, " ")
			name, _, _ := strings.Cut(label, " ")
			end := x + s.cells(action)
			if key, ok := actionKeys[name]; ok && !strings.HasSuffix(label, "...") {
				h.spans = append(h.spans, hitSpan{y, end - s.cells(label), end, mouseIntent{kind: "decision", key: key}})
			}
			x = end + gap
		}
	}
}

func (h dockHits) hit(event tea.Mouse) mouseIntent {
	if event.Mod != 0 || event.X < 0 || event.X >= h.width || event.Y < h.top || event.Y >= h.height {
		return mouseIntent{}
	}
	if event.Button != tea.MouseLeft {
		return h.wheel(event)
	}
	return h.click(event)
}

func (h dockHits) click(event tea.Mouse) mouseIntent {
	if row := event.Y - h.editorY; row >= 0 && row < h.editorRows {
		return mouseIntent{kind: "caret", index: h.editorStart + row}
	}
	for _, span := range h.spans {
		y := h.panelY + span.y
		if span.y < 0 {
			y = h.height - 1
		}
		if event.Y == y && event.X >= span.left && event.X < span.right {
			return span.intent
		}
	}
	return mouseIntent{}
}

func (h dockHits) wheel(event tea.Mouse) mouseIntent {
	if event.Y < h.panelY || event.Y >= h.panelY+h.panelRows || event.X >= h.panelWidth {
		return mouseIntent{}
	}
	if event.Button == tea.MouseWheelUp {
		return mouseIntent{kind: "wheel", key: tea.KeyUp}
	}
	if event.Button == tea.MouseWheelDown {
		return mouseIntent{kind: "wheel", key: tea.KeyDown}
	}
	return mouseIntent{}
}

func (m *model) mouseEvent(msg tea.Msg) tea.Cmd {
	if !m.mouseEnabled || m.leaving || !m.out.started {
		return nil
	}
	previous := m.mousePending
	m.mousePending = mouseChoice{}
	if m.review != nil && m.machines == nil {
		if wheel, ok := msg.(tea.MouseWheelMsg); ok {
			m.scrollReview(wheel)
		}
		return nil
	}
	if m.dockBlocksPointer() {
		return nil
	}
	return m.applyMouse(msg.(tea.MouseMsg).Mouse(), previous)
}

func (m *model) dockBlocksPointer() bool {
	return m.dockBusy() || m.anchorState().moving || m.panelCommandFocused() && m.panelOpen()
}

func (m *model) applyMouse(event tea.Mouse, previous mouseChoice) tea.Cmd {
	h := m.mouseLayout()
	hit := h.hit(event)
	switch hit.kind {
	case "wheel":
		return m.scrollPanel(hit.key, tea.MouseWheelMsg(event))
	case "item":
		return m.mouseItem(hit.index, previous)
	case "decision":
		return m.mouseDecision(hit.key, previous)
	case "caret":
		e := &m.input.composer
		rows := e.rows(&m.screen, h.editorWidth)
		left := promptCells
		if hit.index == h.editorCaret {
			left += m.screen.width - h.editorWidth
		}
		e.placeOnRow(&m.screen, rows[hit.index], max(0, event.X-left))
		e.rowAffinity = hit.index + 1
		e.undo.typing = false
		return m.syncPopup(false)
	default:
		if !m.panelOpen() && !m.popupShown() {
			return m.mouseBand(hit.kind)
		}
	}
	return nil
}

func (m *model) mouseBand(id string) tea.Cmd {
	switch id {
	case "model", "effort":
		return m.executeSlash("model", "")
	case "approval":
		return m.executeSlash("settings", "")
	case "sandbox":
		return m.executeSlash("sandbox", "")
	}
	return nil
}

func (m *model) scrollPanel(key rune, wheel tea.MouseWheelMsg) tea.Cmd {
	switch {
	case m.pickerOpen():
		m.wheelList(wheel)
	case m.popupShown():
		m.input.popup.move(panelScrollStep(tea.KeyPressMsg{Code: key}.String()))
	case len(m.approvals) > 0:
		return m.wheelDecision(key)
	case m.confirm == nil && m.info != nil:
		if m.info.cursor >= 0 {
			return m.updateKey(tea.KeyPressMsg{Code: key})
		}
		m.wheelInfo(wheel)
	default:
		return m.updateKey(tea.KeyPressMsg{Code: key})
	}
	return nil
}

func (m *model) wheelDecision(key rune) tea.Cmd {
	if !m.approvals[0].steer && !m.typingAnswer() {
		return m.updateKey(tea.KeyPressMsg{Code: key})
	}
	return nil
}

func (m *model) mouseItem(index int, previous mouseChoice) tea.Cmd {
	switch {
	case len(m.approvals) > 0:
		return m.mouseOption(index)
	case m.list != nil:
		m.moveList(index - m.list.cursor)
	case m.popupShown():
		return m.clickPopup(index, previous)
	case m.settings != nil:
		m.settings.focus, m.settings.reserveEditing = index, false
		return nil
	case m.login != nil:
		return m.clickLogin(index, previous)
	case m.info != nil:
		m.info.cursor = index
	default:
		return nil
	}
	return m.updateKey(tea.KeyPressMsg{Code: tea.KeyEnter})
}

func (m *model) clickLogin(index int, previous mouseChoice) tea.Cmd {
	p := m.login
	p.cursor = index
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	if p.phase == loginMethods {
		method := p.methods[index]
		if method.kind == signOutKind || method.kind == removeSlotKind {
			return m.confirmMouse(mouseChoice{login: p, id: method.slotID, index: index, key: tea.KeyEnter}, previous, enter)
		}
	}
	return m.updateKey(enter)
}

func (m *model) clickPopup(index int, previous mouseChoice) tea.Cmd {
	popup := m.input.popup
	popup.move(index - popup.cursor)
	if previous.popup != popup || previous.id != popup.selected() || previous.index != index {
		m.mousePending = mouseChoice{popup: popup, id: popup.selected(), index: index}
		return nil
	}
	return m.updateKey(tea.KeyPressMsg{Code: tea.KeyTab})
}

func (m *model) mouseOption(index int) tea.Cmd {
	card := m.approvals[0].card
	if card.typing || card.sent {
		return nil
	}
	if card.ask != nil {
		if card.ask.edit != "" || card.ask.panel != "" || m.approvals[0].steer {
			return nil
		}
		previous := card.cursor[card.index]
		card.moveCursor(index - previous)
		if card.cursor[card.index] != previous {
			card.ask.inputSeq++
		}
		return m.updateKey(tea.KeyPressMsg{Code: tea.KeySpace})
	}
	card.moveCursor(index - card.cursor[card.index])
	key := tea.KeyPressMsg{Code: tea.KeyEnter}
	if card.multi() {
		key.Code = tea.KeySpace
	}
	return m.updateKey(key)
}

func (m *model) mouseDecision(key rune, previous mouseChoice) tea.Cmd {
	msg := tea.KeyPressMsg{Code: key}
	if key == 'o' {
		msg.Mod = tea.ModCtrl
	}
	if key == tea.KeyTab || key == 'o' {
		return m.updateKey(msg)
	}
	choice := mouseChoice{key: key}
	if len(m.approvals) > 0 {
		open := m.approvals[0]
		choice.answer, choice.armed = open.answer, open.armedAt
		if key == 'y' || key == 'a' {
			choice.proof = previous.proof
			if !m.matchesApproval(choice.proof, open) {
				choice.proof = m.approvalProof(open)
			}
		}
	} else {
		choice.confirm, choice.armed = m.confirm, m.confirm.armedAt
	}
	if !m.decisionArmed(choice.armed) {
		return nil
	}
	return m.confirmMouse(choice, previous, msg)
}

func (m *model) confirmMouse(choice, previous mouseChoice, msg tea.KeyPressMsg) tea.Cmd {
	until := previous.until
	previous.until = time.Time{}
	if choice == previous && m.now().Before(until) {
		m.clearHint()
		return m.updateKey(msg)
	}
	choice.until = m.now().Add(hintWindow)
	m.mousePending = choice
	return m.setHint("Click again to confirm", "mouse")
}

func (m *machineModel) machineMouse(msg tea.MouseMsg) tea.Cmd {
	active := &m.active.model
	if !active.mouseEnabled || m.panel.working || m.panel.form != nil || active.out.printing {
		return nil
	}
	hit := active.mouseLayout().hit(msg.Mouse())
	switch hit.kind {
	case "wheel":
		return m.machineKey(tea.KeyPressMsg{Code: hit.key})
	case "item":
		m.panel.cursor = hit.index
		return m.machineKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	return nil
}

func (h *dockHits) optionRows(first int, options []string) {
	if h == nil {
		return
	}
	for i := range options {
		h.item(first+i, i)
	}
}

func (h *dockHits) scrolledOptions(body, options []string, start int) {
	if h == nil {
		return
	}
	for i, line := range body {
		if line == options[start+i] {
			h.item(i+1, start+i)
		}
	}
}
