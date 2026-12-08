package tui

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type patchKey struct{ threadID, itemID string }

type requestKey struct{ threadID, requestID string }

type approval struct {
	method    string
	requestID string
	threadID  string
	turnID    string
	itemID    string
	command   string
	cwd       string
	reason    string
	scroll    int
	answer    chan requestAnswer
	card      *questionCard
}

func (m *model) applyRequest(msg serverRequestMsg) tea.Cmd {
	if msg.method == "item/tool/requestUserInput" {
		return m.applyQuestion(msg)
	}
	request, err := decodeApproval(msg.method, msg.params)
	if err != nil {
		msg.answer <- requestAnswer{err: err}
		m.errorf("approval request failed: %v; reconnect and retry the turn", err)
		return nil
	}
	if m.requestClosed(request.threadID, msg) {
		return nil
	}
	if open := m.openRequest(request.threadID, msg.requestID); open != nil {
		open.answer = msg.answer
		return nil
	}
	request.requestID = msg.requestID
	request.answer = msg.answer
	if len(m.approvals) == 0 && !m.loginTyping() {
		m.input.field = textField{}
	}
	m.approvals = append(m.approvals, request)
	return m.awaitDecision(request.threadID, request.turnID, stateAwaitingApproval, "Waiting for approval")
}

func (m *model) awaitDecision(threadID, turnID, state, line string) tea.Cmd {
	if !m.acceptThread(threadID) {
		return nil
	}
	if !m.turnEnded(turnID) {
		m.setState(state)
	}
	return m.notify(m.notifyLine(line))
}

func (m *model) requestClosed(threadID string, msg serverRequestMsg) bool {
	if _, resolved := m.live.resolved[requestKey{threadID, msg.requestID}]; !resolved {
		return false
	}
	msg.answer <- requestAnswer{err: fmt.Errorf("request %s is already resolved", msg.requestID)}
	return true
}

func (m *model) openRequest(threadID, requestID string) *approval {
	for i := range m.approvals {
		if open := &m.approvals[i]; open.threadID == threadID && open.requestID == requestID {
			return open
		}
	}
	return nil
}

func (m *model) applyPatchUpdated(params jsontext.Value) error {
	event, err := decodeParams[rpc.FileChangePatchUpdatedNotification](params)
	if err != nil {
		return err
	}
	if m.live.patches == nil {
		m.live.patches = make(map[patchKey][]rpc.FileChange)
	}
	m.live.patches[patchKey{event.ThreadID, event.ItemID}] = sanitizeItem(rpc.Item{Changes: event.Changes}).Changes
	return nil
}

func (m *model) patchShown(key patchKey) bool {
	return slices.ContainsFunc(m.approvals, func(open approval) bool {
		return open.threadID == key.threadID && open.itemID == key.itemID
	})
}

func (m *model) forgetPatch(key patchKey) {
	if !m.patchShown(key) {
		delete(m.live.patches, key)
	}
}

func (m *model) forgetUnshownPatches() {
	maps.DeleteFunc(m.live.patches, func(key patchKey, _ []rpc.FileChange) bool { return !m.patchShown(key) })
}

func (m *model) applyRequestResolved(params jsontext.Value) error {
	event, err := decodeParams[rpc.ServerRequestResolvedNotification](params)
	if err != nil {
		return err
	}
	if m.live.resolved == nil {
		m.live.resolved = make(map[requestKey]struct{})
	}
	m.live.resolved[requestKey{event.ThreadID, event.RequestID}] = struct{}{}
	index := slices.IndexFunc(m.approvals, func(open approval) bool {
		return open.threadID == event.ThreadID && open.requestID == event.RequestID
	})
	if index < 0 {
		return nil
	}
	card := m.approvals[index].card
	m.dropApproval(index)
	if card != nil {
		m.noticef("%s", questionResolvedNotice(event.Resolution, card.attempts > 0))
		if event.Resolution == "timedOut" {
			m.commit(card.entryKey("question-status")+":timedOut", append(m.gutterRows(strings.Join(card.statusLines("Timed out"), "\n"), nil), ""))
		}
	} else {
		m.noticef("%s", resolvedNotice(event.Resolution))
	}
	return nil
}

func resolvedNotice(resolution string) string {
	switch resolution {
	case "answered":
		return "Approval answered in another window"
	case "cancelled":
		return "Approval dismissed in another window"
	case "interrupted":
		return "Approval closed: the turn was interrupted"
	}
	return "Approval closed: the agent continues without an answer"
}

func (m *model) dropApproval(index int) {
	open := m.approvals[index]
	m.approvals = slices.Delete(m.approvals, index, index+1)
	delete(m.live.patches, patchKey{open.threadID, open.itemID})
	if index == 0 {
		m.handOverField(open)
	}
	if len(m.approvals) == 0 && (m.thread.state == stateAwaitingApproval || m.thread.state == stateAwaitingInput) {
		m.setState(stateRunning)
	}
}

func (m *model) abandonApprovals(cause error) {
	for len(m.approvals) > 0 {
		open := m.approvals[0]
		answer := open.answer
		if open.card != nil {
			answer = open.card.answer
		}
		select {
		case answer <- requestAnswer{err: cause}:
		default:
		}
		m.dropApproval(0)
	}
}

var approvalDecisions = map[string]string{
	"y":   "accept",
	"a":   "acceptForSession",
	"n":   "decline",
	"esc": "cancel",
}

func (m *model) scrollApproval(key string) bool {
	step := panelScrollStep(key)
	if step == 0 {
		return false
	}
	m.approvals[0].scroll = m.screen.scrolled(m.approvalPanel(), step)
	return true
}

func (m *model) answerApprovalKey(key string) tea.Cmd {
	if m.scrollApproval(key) {
		return nil
	}
	decision, ok := approvalDecisions[key]
	if !ok {
		return nil
	}
	open := m.approvals[0]
	open.answer <- requestAnswer{value: rpc.CommandExecutionRequestApprovalResponse{Decision: decision}}
	m.dropApproval(0)
	if key == "esc" {
		return m.interruptTurn(open.threadID, open.turnID)
	}
	return nil
}

func (m *model) approvalPanel() panelView {
	current := m.approvals[0]
	title := "Approval · " + approvalKind(current.method)
	if len(m.approvals) > 1 {
		title += fmt.Sprintf(" (1 of %d)", len(m.approvals))
	}
	title += " · " + m.screen.theme.paint(roleDim, "Waiting")
	return panelView{kind: "approval", id: current.itemID, layout: panelApproval, decision: true, title: title, body: m.approvalLines(current), actions: approvalChoices(&m.screen, threadHue(m.thread.id)), cursor: -1, scroll: current.scroll}
}

func approvalKind(method string) string {
	if method == "item/fileChange/requestApproval" {
		return "Apply file changes"
	}
	return "Run command"
}

func (m *model) approvalLines(current approval) []string {
	var lines []string
	if current.threadID != m.thread.id {
		lines = append(lines, "From thread "+textinput.Escaped(current.threadID))
	}
	if current.card != nil {
		lines = append(lines, current.card.reviewLines()...)
	}
	lines = append(lines, approvalDetails(current)...)
	for _, change := range m.approvalChanges(current) {
		lines = append(lines, m.approvalChangeLines(change)...)
	}
	return lines
}

func approvalDetails(current approval) []string {
	var lines []string
	if current.command != "" {
		cmdLines := strings.Split(textinput.Escaped(current.command), "\n")
		cmdLines[0] = "$ " + cmdLines[0]
		lines = append(lines, cmdLines...)
	}
	if current.cwd != "" {
		lines = append(lines, "cwd "+textinput.Escaped(current.cwd))
	}
	if current.reason != "" {
		lines = append(lines, "reason: "+textinput.Escaped(current.reason))
	}
	return lines
}

func (m *model) approvalChanges(current approval) []rpc.FileChange {
	if changes, ok := m.live.patches[patchKey{current.threadID, current.itemID}]; ok {
		return changes
	}
	index := slices.IndexFunc(m.live.items, func(item liveItem) bool { return item.ID == current.itemID })
	if index < 0 {
		return nil
	}
	return m.live.items[index].Changes
}

func (m *model) approvalChangeLines(change rpc.FileChange) []string {
	header := changeLabel(change.Kind) + " " + change.Path
	if change.DiffOmitted {
		return []string{header, "diff omitted, larger than 1 MiB"}
	}
	lines := []string{fmt.Sprintf("%s +%d −%d", header, change.Additions, change.Deletions)}
	rows := parseDiff(change.Diff)
	width := numberWidth(rows)
	first := slices.IndexFunc(rows, func(r diffRow) bool { return r.kind == diffHunk })
	if first < 0 {
		return lines
	}
	for _, r := range rows[first:] {
		lines = append(lines, m.diffRowText(r, width))
	}
	return lines
}

func approvalChoices(screen *screenState, hue int) []string {
	return []string{screen.dockTheme().liveTag(hue, "[y] accept") + "  [a] accept for session", "[n] decline  [esc] cancel and interrupt"}
}
