package tui

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const decisionArmWindow = 500 * time.Millisecond

type patchKey struct{ threadID, itemID string }

type requestKey struct{ threadID, requestID string }

type approval struct {
	method       string
	requestID    string
	shownID      string
	threadID     string
	turnID       string
	itemID       string
	command      string
	cwd          string
	reason       string
	escalated    bool
	scroll       int
	armedAt      time.Time
	armScheduled time.Time
	deadline     time.Time
	steer        bool
	answer       chan requestAnswer
	card         *questionCard
}

type approvalArmedMsg struct{}

func (m *model) decisionArmed(armedAt time.Time) bool {
	return !armedAt.IsZero() && m.now().Sub(armedAt) >= decisionArmWindow
}

func (m *model) resetArm(item *approval) {
	item.armedAt = m.now()
	item.armScheduled = time.Time{}
}

func (m *model) needsApprovalArm(open approval) bool {
	if open.card != nil && open.card.ask == nil || open.armedAt.IsZero() || open.armedAt.Equal(open.armScheduled) {
		return false
	}
	return !open.steer || !m.canSteerApproval()
}

func approvalIdentity(open approval) string {
	id := cmp.Or(open.requestID, open.itemID)
	if open.threadID == "" {
		return id
	}
	return open.threadID + ":" + id
}

func (m *model) shownApprovalID() string {
	if len(m.approvals) == 0 {
		return ""
	}
	if m.approvals[0].shownID != "" {
		return m.approvals[0].shownID
	}
	return approvalIdentity(m.approvals[0])
}

func (m *model) pinHeadApproval(resetArm bool) {
	if len(m.approvals) == 0 {
		return
	}
	m.approvals[0].shownID = approvalIdentity(m.approvals[0])
	if resetArm {
		m.armDecision(&m.approvals[0])
	}
}

func (m *model) syncShownApproval() {
	if len(m.approvals) == 0 {
		return
	}
	pinned := slices.IndexFunc(m.approvals, func(open approval) bool {
		return open.shownID != "" && open.shownID == approvalIdentity(open)
	})
	if pinned == 0 {
		return
	}
	if pinned > 0 {
		active := m.approvals[pinned]
		copy(m.approvals[1:pinned+1], m.approvals[0:pinned])
		m.approvals[0] = active
		return
	}
	m.pinHeadApproval(m.approvals[0].armedAt.IsZero())
}

func (m *model) enqueueApproval(request approval) {
	if request.card != nil {
		request.deadline = request.card.deadline
	}
	if len(m.approvals) > 0 && m.approvals[0].shownID == "" {
		m.approvals[0].shownID = approvalIdentity(m.approvals[0])
	}
	m.approvals = append(m.approvals, request)
	m.syncShownApproval()
}

func (m *model) scheduleApprovalArm() tea.Cmd {
	if m.leaving || len(m.approvals) == 0 {
		return nil
	}
	m.syncShownApproval()
	open := &m.approvals[0]
	if !m.needsApprovalArm(*open) {
		return nil
	}
	open.armScheduled = open.armedAt
	if m.decisionArmed(open.armedAt) {
		return nil
	}
	wait := max(decisionArmWindow-m.now().Sub(open.armedAt), time.Millisecond)
	return m.conn.link.scope(tea.Tick(wait, func(time.Time) tea.Msg { return approvalArmedMsg{} }))
}

func (m *model) hasDecision() bool {
	return len(m.approvals) > 0 || m.confirm != nil
}

func (m *model) rearmOpenDecision() {
	if len(m.approvals) > 0 && !m.typingAnswer() && !m.editingAsk() {
		m.resetArm(&m.approvals[0])
	}
	if m.confirm != nil {
		m.confirm.armedAt = m.now()
	}
}

func (m *model) armDecision(item *approval) {
	m.resetArm(item)
	if item.card != nil {
		item.steer = item.card.ask != nil && m.canSteerInDock() && m.composerHasDraft()
		return
	}
	item.steer = m.canSteerApproval() && m.composerHasDraft()
}

func (m *model) composerHasDraft() bool {
	draft := m.input.draft()
	return len(draft.chips) != 0 || !textinput.Blank(draft.Value())
}

func (m *model) canSteerInDock() bool {
	return m.confirm == nil && m.list == nil && m.help == nil && m.settings == nil && m.login == nil && m.info == nil
}

func (m *model) canSteerApproval() bool {
	return m.review == nil && m.canSteerInDock()
}

func (m *model) approvalSteerable() bool {
	return m.input.panelDraft == nil && len(m.approvals) > 0 && m.approvals[0].card == nil && m.canSteerApproval()
}

func (m *model) applyRequest(msg serverRequestMsg) tea.Cmd {
	if msg.method == "item/tool/requestUserInput" {
		return m.applyQuestion(msg)
	}
	request, err := decodeApproval(msg.method, msg.params)
	if err != nil {
		msg.answer <- requestAnswer{err: err}
		m.errorf("Approval request failed: %s. Reconnect and retry the turn.", failureCause(err))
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
	m.enqueueApproval(request)
	m.noteSubagentWaiting(request.threadID, true)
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
	changes := sanitizeItem(rpc.Item{Changes: event.Changes}).Changes
	if m.live.patches == nil {
		m.live.patches = make(map[patchKey][]rpc.FileChange)
	}
	m.live.patches[patchKey{event.ThreadID, event.ItemID}] = changes
	if event.ThreadID == m.thread.id {
		if index, ok := m.live.byID[event.ItemID]; ok {
			m.live.items[index].Changes = changes
			m.refreshToolReview(&m.live.items[index])
		}
	}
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
		m.noteAskResolution(card, event.Resolution)
		if card.ask != nil {
			m.noticef("%s", askResolution(event.Resolution))
			return nil
		}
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
	m.noteSubagentWaiting(open.threadID, false)
	if index == 0 {
		m.handOverField(open)
		m.pinHeadApproval(true)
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

func (m *model) answerApprovalKey(msg tea.KeyPressMsg) tea.Cmd {
	open := &m.approvals[0]
	if open.steer && m.canSteerApproval() {
		return m.steerApprovalKey(msg, open)
	}
	key := msg.String()
	if m.scrollApproval(key) {
		return nil
	}
	if key == "tab" && m.canSteerApproval() {
		open.steer = true
		return nil
	}
	decision, ok := approvalDecisions[key]
	if !ok || !m.decisionArmed(open.armedAt) {
		return nil
	}
	return m.answerVisibleApproval(key, decision)
}

func (m *model) answerVisibleApproval(key, decision string) tea.Cmd {
	if m.screen.height < decisionMinWindow || panelRowWidth(&m.screen) < len(approvalReviewKey) {
		return nil
	}
	current := m.approvals[0]
	current.answer <- requestAnswer{value: rpc.CommandExecutionRequestApprovalResponse{Decision: decision}}
	m.dropApproval(0)
	if key == "esc" {
		return m.interruptTurn(current.threadID, current.turnID)
	}
	return nil
}

func (m *model) steerApprovalKey(msg tea.KeyPressMsg, open *approval) tea.Cmd {
	key := msg.String()
	switch key {
	case "tab", "esc":
		open.steer = false
		m.resetArm(open)
		return nil
	case "enter":
		if !m.composerHasDraft() {
			return nil
		}
		command := m.enterPrompt()
		if !m.composerHasDraft() {
			open.steer = false
			m.resetArm(open)
		}
		return command
	case "alt+enter":
		return m.queueFollowup()
	case "ctrl+v":
		return m.clipboardImage()
	default:
		return m.composerKey(msg, key)
	}
}

func (m *model) approvalPanel() panelView {
	current := m.approvals[0]
	icons := m.iconSet()
	title := "Approval" + icons.separator + approvalKind(current.method)
	if len(m.approvals) > 1 {
		title += fmt.Sprintf(" (1 of %d)", len(m.approvals))
	}
	actions := approvalChoices(&m.screen, threadHue(m.thread.id), m.decisionArmed(current.armedAt))
	if current.steer && m.canSteerApproval() {
		actions = steerApprovalChoices(&m.screen, threadHue(m.thread.id))
	}
	return panelView{kind: "approval", id: current.itemID, layout: panelApproval, decision: true, title: title, body: m.approvalLines(current, false), actions: actions, cursor: -1, scroll: current.scroll}
}

func approvalKind(method string) string {
	if method == "item/fileChange/requestApproval" {
		return "Apply file changes"
	}
	return "Run command"
}

func (m *model) approvalLines(current approval, full bool) []string {
	if current.card != nil && current.card.ask != nil {
		return []string{"Ask · " + pluralText(len(current.card.params.Questions), "question") + " · Waiting"}
	}
	var lines []string
	if current.threadID != m.thread.id {
		lines = append(lines, "From thread "+textinput.Escaped(current.threadID))
	}
	if current.card != nil {
		lines = append(lines, current.card.reviewLines()...)
	}
	lines = append(lines, m.approvalDetails(current, full)...)
	for _, change := range m.approvalChanges(current) {
		lines = append(lines, m.approvalChangeLinesMode(change, full)...)
	}
	return lines
}

func (m *model) wrappedApprovalCommandRows(text string) []string {
	width := max(1, panelBodyWidth(&m.screen)-2)
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		wrapped := m.screen.method.Hardwrap(m.screen.expand(line), width, true)
		first, rest, more := strings.Cut(wrapped, "\n")
		rows = append(rows, first)
		for more {
			first, rest, more = strings.Cut(rest, "\n")
			rows = append(rows, "  "+first)
		}
	}
	rows[0] = "$ " + rows[0]
	return rows
}

func (m *model) approvalDetails(current approval, full bool) []string {
	var lines []string
	if current.command != "" {
		text := textinput.ApprovalText(current.command)
		if full {
			lines = strings.Split("$ "+text, "\n")
		} else {
			lines = m.wrappedApprovalCommandRows(text)
		}
	}
	if current.cwd != "" {
		path := textinput.Escaped(current.cwd)
		if !full {
			room := panelBodyWidth(&m.screen) - len("cwd ")
			path = m.screen.fitSuffix(path, room)
		}
		lines = append(lines, "cwd "+path)
	}
	if current.escalated {
		lines = append(lines, "Escalated: this command runs outside the harness sandbox.")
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
	return m.approvalChangeLinesMode(change, false)
}

func (m *model) approvalChangeHeader(change rpc.FileChange, room int) string {
	label := changeLabel(change.Kind) + " "
	counts := ""
	if !change.DiffOmitted {
		minus := "−"
		if m.iconSet().ascii {
			minus = "-"
		}
		counts = fmt.Sprintf(" +%d %s%d", change.Additions, minus, change.Deletions)
	}
	path := change.Path
	if space := room - m.screen.cells(label) - m.screen.cells(counts); space > 3 {
		path = m.screen.fitSuffix(path, space)
	}
	return label + path + counts
}

func (m *model) approvalChangeLinesMode(change rpc.FileChange, full bool) []string {
	room := 0
	if !full {
		room = panelBodyWidth(&m.screen)
	}
	lines := []string{m.approvalChangeHeader(change, room)}
	if change.DiffOmitted {
		return append(lines, "diff omitted, larger than 1 MiB")
	}
	if change.ASTSummary != nil {
		summary := *change.ASTSummary
		collapsed := !full && summary.CollapseBody
		astLines := m.astHeaderLines(summary, collapsed)
		lines = append(lines, astLines...)
		if collapsed && len(astLines) > 0 {
			return lines
		}
	}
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

const approvalReviewKey = "Ctrl+O"

func (s *screenState) compactApprovalHint(action string) string {
	if strings.HasPrefix(action, "Esc back to card") {
		if panelRowWidth(s) >= len("Ctrl+O full view") {
			return "Ctrl+O full view"
		}
		return approvalReviewKey
	}
	for _, hint := range [...]string{"n decline · Esc cancel · Ctrl+O full view", "n decline · Ctrl+O full view", "n decline Ctrl+O"} {
		if s.cells(hint) <= panelRowWidth(s) {
			return s.iconSet().hint(hint)
		}
	}
	return approvalReviewKey
}

func approvalChoices(screen *screenState, hue int, armed bool) []string {
	second := screen.iconSet().hint("n decline · Esc cancel · Tab steer · Ctrl+O full view")
	if !armed {
		return []string{screen.iconSet().hint("y accept · arming… · a accept for thread"), second}
	}
	th := screen.dockTheme()
	return []string{th.liveTag(hue, "y accept") + screen.iconSet().separator + th.paint(roleDim, "a accept for thread"), second}
}

func steerApprovalChoices(screen *screenState, hue int) []string {
	th := screen.dockTheme()
	return []string{th.liveTag(hue, "Enter steer") + screen.iconSet().separator + th.paint(roleDim, "Tab card"), screen.iconSet().hint("Esc back to card · Ctrl+O full view")}
}
