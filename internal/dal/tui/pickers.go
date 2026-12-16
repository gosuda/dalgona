package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const activeSuffix = " (active)"

const (
	listHint         = "↑/↓ choose · Enter select · Esc close"
	modelHint        = "↑/↓ choose · </> effort · Enter select · Esc close"
	modelSaveFailure = "Could not save"
	autoHint         = "Ctrl+T auto · "
	presetHint       = "↑/↓ choose · Tab switch scope · Enter select · Delete reset · Esc close"
	queueHint        = "↑/↓ move · Esc close"
)

func (m *model) openList(list *listPanel) {
	m.closeList()
	m.list = list
}

func (m *model) closeList() {
	if m.list != nil {
		m.list.stopResumeSearch()
	}
	m.list = nil
	m.input.field = textField{}
}

const queueKind = "queue"

func (m *model) openQueue() {
	m.openList(&listPanel{kind: queueKind, title: "Queued follow-ups", items: queueItems(m.queue)})
}

func queueItems(queue []followup) []listItem {
	items := make([]listItem, 0, len(queue))
	for i, item := range queue {
		first, _, _ := strings.Cut(item.text, "\n")
		items = append(items, listItem{id: fmt.Sprint(i), label: fmt.Sprintf("%d. %s", i+1, textinput.DisplayLine(first))})
	}
	return items
}

func (m *model) syncQueue() {
	if m.list == nil || m.list.kind != queueKind {
		return
	}
	m.list.items = queueItems(m.queue)
	m.list.cursor = min(m.list.cursor, max(0, len(m.list.items)-1))
}

func (m *model) queueKey(key string) {
	if key == "esc" {
		m.closeList()
		return
	}
	m.listMove(key)
}

func (m *model) listRows(view panelView) int {
	rows := panelRows(panelList, m.screen.height)
	return max(1, m.screen.fitPanelBody(&view, rows))
}

func (m *model) listPanelView() panelView {
	list := m.list
	items := list.visible(m.listQuery())
	compact := m.screen.width <= compactPanelColumns && list.kind != "resume"
	titleCells := 0
	if !compact {
		titleCells = m.listLabelCells(items)
	}
	body := make([]string, 0, len(items))
	for pos, item := range items {
		if compact {
			item.detail = ""
		}
		body = append(body, m.listLine(item, pos == list.cursor, titleCells))
	}
	cursor := list.cursor
	if len(list.items) == 0 && list.empty != "" {
		body, cursor = []string{list.empty}, -1
	}
	preview := m.listPreview(items, body, cursor)
	return panelView{kind: list.kind, layout: panelList, title: list.title, body: body, preview: preview, actions: m.listActions(items), cursor: cursor, scroll: list.scroll}
}

func (m *model) listPreview(items []listItem, body []string, cursor int) []string {
	if cursor < 0 || cursor >= len(items) {
		return nil
	}
	if m.list.kind == "resume" {
		return m.resumePreview()
	}
	width := panelBodyWidth(&m.screen)
	item := items[cursor]
	if item.detail == "" {
		return nil
	}
	if m.screen.width > compactPanelColumns {
		if m.list.kind != presetKind && m.list.kind != deciderKind {
			return nil
		}
		if m.screen.cells(body[cursor]) <= width {
			return nil
		}
	}
	return m.screen.wrap(item.detail, width)
}

func (m *model) listActions(items []listItem) []string {
	p, icons := m.list, m.iconSet()
	compact := m.screen.compactPanel(panelList)
	if p.err != "" {
		if compact {
			return []string{p.err, m.listEscape()}
		}
		return []string{p.err}
	}
	if p.search != nil && p.search.err != "" {
		status := "Search failed: " + p.search.err
		if compact {
			return []string{status, "Tab retry" + icons.separator + m.listEscape()}
		}
		return []string{"Tab retry" + icons.separator + status}
	}
	hint := p.hint(items)
	if !compact {
		return []string{icons.hint(hint)}
	}
	escape := m.listEscape()
	if status, _, ok := strings.Cut(hint, " Esc clears the filter."); ok {
		return []string{status, escape}
	}
	hint = strings.TrimSuffix(hint, " · Esc close")
	return []string{strings.Replace(hint, "↑/↓ choose", "↑/↓ move", 1) + panelHintSeparator + escape}
}

func (m *model) listEscape() string {
	switch {
	case m.list.pending != "":
		return "Esc back"
	case m.input.field.value() != "":
		return "Esc clear filter"
	case m.list.kind == deciderKind:
		return "Esc back"
	}
	return "Esc close"
}

func (p *listPanel) hint(items []listItem) string {
	switch p.kind {
	case "model":
		if p.cursor < 0 || p.cursor >= len(items) {
			return listHint
		}
		return p.efforts[items[p.cursor].id].hint()
	case presetKind:
		return presetHint
	case "resume":
		return p.resumeHint()
	case queueKind:
		return queueHint
	case historyKind:
		return historyHint
	}
	return listHint
}

func (m *model) listLine(item listItem, selected bool, titleCells int) string {
	if m.list.kind == "resume" {
		return m.resumeLine(item, selected, titleCells)
	}
	rowTheme := m.screen.dockTheme()
	label := rowTheme.paint(roleText, item.label)
	if selected {
		label = rowTheme.paintBold(roleText, item.label)
	}
	line := label
	if m.listLead(item) {
		line = rowTheme.paint(roleDim, item.lead) + label
	}
	if item.active {
		line += rowTheme.paint(roleDim, activeSuffix)
	}
	if m.list.kind == deciderKind && m.screen.cells(item.detail)+titleCells+2 > panelBodyWidth(&m.screen) {
		item.detail = strings.TrimPrefix(item.detail, "decisions:")
	}
	if item.detail != "" {
		line = m.screen.pad(m.screen.fit(line, titleCells), titleCells) + "  " + rowTheme.paint(roleDim, item.detail)
	}
	if pick, ok := m.list.efforts[item.id]; ok {
		effort := "  " + m.effortControl(pick, selected)
		room := max(0, panelBodyWidth(&m.screen)-m.screen.cells(effort))
		line = m.screen.fit(line, room) + effort
	}
	return line
}

func (m *model) listLead(item listItem) bool {
	return item.lead != "" && m.listQuery() == ""
}

func (m *model) listLabelCells(items []listItem) int {
	if m.list.kind == "resume" {
		return m.resumeTitleCells(items)
	}
	width, detail := 0, 0
	for _, item := range items {
		label := item.label
		if m.listLead(item) {
			label = item.lead + label
		}
		if item.active {
			label += activeSuffix
		}
		width = max(width, m.screen.cells(label))
		detail = max(detail, m.screen.cells(item.detail))
	}
	room := panelBodyWidth(&m.screen) - 2
	return min(width, max(room/2, room-detail))
}

func (m *model) resumeLine(item listItem, selected bool, titleCells int) string {
	title := item.label
	if item.active {
		title += activeSuffix
	}
	rowTheme := m.screen.dockTheme()
	head := rowTheme.paint(roleText, m.screen.pad(m.screen.fit(title, titleCells), titleCells))
	if selected {
		head = rowTheme.paintBold(roleText, m.screen.pad(m.screen.fit(title, titleCells), titleCells))
	}
	line := head
	if item.date != "" {
		line += "  " + rowTheme.paint(roleDim, m.screen.padLeft(item.date, resumeDateCells))
	} else {
		line += "  " + strings.Repeat(" ", resumeDateCells)
	}
	if item.detail != "" {
		line += "  " + rowTheme.paint(roleDim, item.detail)
	}
	return line
}

func (m *model) resumeTitleCells(items []listItem) int {
	width := 0
	state := 0
	for _, item := range items {
		title := item.label
		if item.active {
			title += activeSuffix
		}
		width = max(width, m.screen.cells(title))
		state = max(state, m.screen.cells(item.detail))
	}
	budget := panelBodyWidth(&m.screen) - 2 - resumeDateCells - 2 - state
	return min(width, max(1, budget))
}

func (m *model) highlighted() (listItem, bool) {
	items := m.list.visible(m.listQuery())
	if m.list.cursor < 0 || m.list.cursor >= len(items) {
		return listItem{}, false
	}
	return items[m.list.cursor], true
}

func (m *model) moveList(delta int) {
	count := len(m.list.visible(m.listQuery()))
	if count == 0 {
		m.list.cursor = 0
		return
	}
	m.list.cursor = (m.list.cursor + delta%count + count) % count
}

const listWheelRows = 3

func (m *model) wheelList(msg tea.MouseWheelMsg) {
	if msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown {
		return
	}
	delta := listWheelRows
	if msg.Button == tea.MouseWheelUp {
		delta = -listWheelRows
	}
	count := len(m.list.visible(m.listQuery()))
	if count == 0 {
		return
	}
	view := m.listPanelView()
	capacity := max(1, m.screen.panelBodyCapacity(&view, panelRows(panelList, m.screen.height)))
	start, _, _ := m.screen.panelWindow(view, capacity)
	view.cursor = -1
	view.scroll = min(max(start+delta, 0), max(count-capacity, 0))
	_, visible, _ := m.screen.panelWindow(view, capacity)
	m.list.scroll = view.scroll
	last := view.scroll + len(visible) - 1
	m.list.cursor = min(max(m.list.cursor, m.list.scroll), last)
}

func (m *model) listKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.list.kind == queueKind {
		m.queueKey(msg.String())
		return nil
	}
	switch key := msg.String(); key {
	case "enter":
		return m.listEnter()
	case "esc":
		m.escapeList()
	case "tab":
		return m.listTab()
	case "delete", "backspace":
		return m.listDelete(msg)
	default:
		if !m.listMove(key) {
			m.listEdit(msg)
		}
	}
	return nil
}

func (m *model) listTab() tea.Cmd {
	if m.list.kind == presetKind {
		m.togglePresetScope()
		return nil
	}
	if search := m.list.search; search != nil && search.cancel == nil && (search.err != "" || search.nextCursor != "") {
		return m.fetchResumeMatches(search, 0)
	}
	return nil
}

func (m *model) listDelete(msg tea.KeyPressMsg) tea.Cmd {
	if m.list.kind == historyKind && (msg.String() == "delete" || m.input.field.value() == "") {
		m.removeHistory()
		return nil
	}
	if m.list.kind == presetKind && m.list.pending == "" && (msg.String() == "delete" || m.input.field.value() == "") {
		return m.resetPresetChoice()
	}
	m.listEdit(msg)
	return nil
}

func (m *model) listEnter() tea.Cmd {
	if m.list.pending != "" {
		if strings.HasPrefix(m.list.pending, presetRolePrefix) {
			return m.submitRoleOverride()
		}
		return m.sendReview()
	}
	return m.activateChoice()
}

func (m *model) listMove(key string) bool {
	switch key {
	case "up", "ctrl+p":
		m.moveList(-1)
	case "down", "ctrl+n":
		m.moveList(1)
	case "pgup":
		m.moveList(-m.listRows(m.listPanelView()))
	case "pgdown":
		m.moveList(m.listRows(m.listPanelView()))
	default:
		return false
	}
	return true
}

func (m *model) listEdit(msg tea.KeyPressMsg) {
	key := msg.String()
	if m.list.kind == "model" && m.adjustEffort(key) {
		return
	}
	if key == "left" || key == "right" {
		m.input.field.edit(key)
		return
	}
	if m.input.field.edit(key) || (msg.Text != "" && m.typeIntoField(msg.Text)) {
		m.list.cursor = 0
	}
}

func (m *model) escapeList() {
	if m.list.pending != "" {
		m.list.pending = ""
		m.list.err = ""
		m.input.field = textField{}
		return
	}
	if m.input.field.value() != "" {
		m.input.field = textField{}
		m.list.cursor = 0
		return
	}
	if m.list.kind == deciderKind {
		m.returnToPresets()
		return
	}
	m.closeList()
}

func (m *model) adjustEffort(key string) bool {
	if key != "left" && key != "right" && key != "ctrl+t" {
		return false
	}
	item, ok := m.highlighted()
	if !ok {
		return false
	}
	pick, ok := m.list.efforts[item.id]
	if !ok || (key != "ctrl+t" && len(pick.levels) < 2) {
		return false
	}
	pick.adjust(key)
	m.list.efforts[item.id] = pick
	return true
}

func (m *model) activateChoice() tea.Cmd {
	item, ok := m.highlighted()
	if !ok {
		return nil
	}
	kind := m.list.kind
	switch kind {
	case "model":
		return m.saveModel(item)
	case presetKind:
		return m.savePreset(item)
	case deciderKind:
		return m.chooseDecider(item)
	case "advisor":
		return m.toggleAdvisor(item)
	case "review":
		return m.chooseReview(item)
	case historyKind:
		return m.loadHistory(item)
	case copyKind:
		return m.copyChosen(item)
	}
	m.closeList()
	return m.activateClosed(kind, item)
}

func (m *model) activateClosed(kind string, item listItem) tea.Cmd {
	if busyThreadCommands[kind] && m.busyRefusal(kind) {
		return nil
	}
	switch kind {
	case "resume":
		return m.resumeThread(item.id)
	case "tree":
		params := rpc.ThreadLeafSetParams{ThreadID: m.thread.id, TurnID: item.id}
		return m.call("leaf", "dalgona/thread/leaf/set", params, nil, "")
	case "revert":
		m.openRevert(item.id, cmp.Or(item.preview, item.label))
	case "rewind":
		m.openRewind(item.id)
	case "fork":
		params := rpc.ThreadForkParams{ThreadID: m.thread.id, LastTurnID: item.id}
		return m.callSeq(m.resetPendingResume(""), "fork", "thread/fork", params, new(rpc.ThreadForkResponse))
	}
	return nil
}

func (m *model) saveModel(item listItem) tea.Cmd {
	m.list.err = ""
	m.list.pendingEffort = ""
	if pick, ok := m.list.efforts[item.id]; ok && pick.current != pick.base {
		m.list.pendingEffort = pick.current
	}
	return m.setModel(item.id)
}

func (m *model) applyModelResult(msg resultMsg) tea.Cmd {
	if msg.op == "modelEffort" {
		m.thread.effort = msg.text
		m.finishModelPick()
		m.noticef("model set to %s at effort %s", m.thread.modelName, msg.text)
		return nil
	}
	m.thread.modelName = msg.text
	if m.list != nil && m.list.kind == "model" && m.list.pendingEffort != "" {
		effort := m.list.pendingEffort
		m.list.pendingEffort = ""
		params := rpc.ConfigValueWriteParams{KeyPath: "model_reasoning_effort", MergeStrategy: "replace", Value: effort}
		return m.call("modelEffort", "config/value/write", params, nil, effort)
	}
	m.finishModelPick()
	m.noticef("%s", "model set to "+msg.text)
	return nil
}

func (m *model) finishModelPick() {
	if m.list != nil && m.list.kind == "model" {
		m.closeList()
	}
}

func (m *model) saveFailed(msg resultMsg) bool {
	if msg.op != "modelSet" && msg.op != "modelEffort" || m.list == nil || m.list.kind != "model" {
		return false
	}
	m.list.err = singleLine(modelSaveFailure + ": " + failureCause(msg.err))
	m.list.pendingEffort = ""
	return true
}

func (m *model) openThreadList(response *rpc.ThreadListResponse) {
	now := m.now()
	items := make([]listItem, 0, len(response.Data))
	for _, item := range response.Data {
		detail := threadState(item.Status)
		if detail == stateUnknown {
			detail = stateWord(detail, "")
		}
		items = append(items, listItem{id: sanitizeText(item.ID), label: resumeText(cmp.Or(item.Name, item.Preview, item.ID)), keys: []string{resumeText(item.Preview), sanitizeText(item.ID)}, date: threadDate(item, now), detail: detail, active: item.ID == m.thread.id})
	}
	m.openList(&listPanel{kind: "resume", title: "Resume a thread", items: items, openedAt: now})
}

func threadDate(thread rpc.Thread, now time.Time) string {
	seconds := thread.UpdatedAt
	if seconds <= 0 {
		seconds = thread.CreatedAt
	}
	if seconds <= 0 {
		return ""
	}
	return formatResumeDate(time.Unix(seconds, 0), now)
}

func (m *model) staleListReply(msg resultMsg) bool {
	if msg.seq != 0 && msg.seq != m.listSeq {
		return true
	}
	return m.panelOpen() || m.review != nil
}

func (m *model) applyListReply(msg resultMsg) tea.Cmd {
	if m.staleListReply(msg) {
		return nil
	}
	switch msg.op {
	case "models":
		return m.applyModels(msg.value)
	case "threads":
		return m.applyThreads(msg.value)
	}
	return m.applyTree(msg.op, msg.value)
}

func (m *model) applyModels(value any) tea.Cmd {
	response, ok := value.(*rpc.ModelListResponse)
	if !ok {
		return m.unexpectedResult("models")
	}
	m.rememberLevels(response.Data)
	list := newModelList(response.Data, m.thread.modelName, m.thread.effort)
	if len(list.items) == 0 {
		m.noticef("no models are available; run /login <provider> and retry /model")
		return nil
	}
	m.openList(list)
	return nil
}

func (m *model) applyThreads(value any) tea.Cmd {
	response, ok := value.(*rpc.ThreadListResponse)
	if !ok {
		return m.unexpectedResult("threads")
	}
	if len(response.Data) == 0 {
		m.noticef("no threads are available; use /new to start one")
		return nil
	}
	m.openThreadList(response)
	return nil
}

func (m *model) applyTree(op string, value any) tea.Cmd {
	response, ok := value.(*rpc.ThreadTreeResponse)
	if !ok {
		return m.unexpectedResult("thread tree")
	}
	kind, title := treeKind(op)
	var items []listItem
	if op == "tree" {
		items = m.iconSet().branchItems(response.Turns)
	} else {
		items = activeTurnItems(response.Turns)
	}
	if op == "forkTree" || op == "rewindTree" {
		slices.Reverse(items)
	}
	if len(items) == 0 {
		m.noticef("no turns are available on this path; send a prompt first")
		return nil
	}
	m.openList(&listPanel{kind: kind, title: title, items: items, efforts: map[string]effortPick{}})
	return nil
}

func treeRow(turn rpc.TreeTurn, lead string) listItem {
	return listItem{id: sanitizeText(turn.TurnID), lead: lead, label: singleLine(turn.Preview), preview: sanitizeText(turn.Preview), detail: sanitizeText(turn.TurnID), active: turn.Active}
}

func activeTurnItems(turns []rpc.TreeTurn) []listItem {
	items := make([]listItem, 0, len(turns))
	for _, turn := range turns {
		if turn.Active {
			items = append(items, treeRow(turn, ""))
		}
	}
	return items
}

func (icons *iconSet) branch(last bool) string {
	if icons.ascii {
		if last {
			return "`- "
		}
		return icons.topRail
	}
	if last {
		return "└─ "
	}
	return "├─ "
}

type branchWalk struct {
	icons    *iconSet
	turns    []rpc.TreeTurn
	children map[int][]int
	items    []listItem
}

func (icons *iconSet) branchItems(turns []rpc.TreeTurn) []listItem {
	walk := branchWalk{icons: icons, turns: turns, children: map[int][]int{}, items: make([]listItem, 0, len(turns))}
	for i, parent := range turnParents(turns) {
		walk.children[parent] = append(walk.children[parent], i)
	}
	for _, siblings := range walk.children {
		slices.SortStableFunc(siblings, func(a, b int) int { return activeFirst(turns[a].Active, turns[b].Active) })
	}
	walk.siblings(walk.children[-1], "")
	return walk.items
}

func activeFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func turnParents(turns []rpc.TreeTurn) []int {
	first := make(map[string]int, len(turns))
	for i, turn := range slices.Backward(turns) {
		first[turn.TurnID] = i
	}
	parents := make([]int, len(turns))
	for i, turn := range turns {
		parents[i] = -1
		if at, ok := first[turn.ParentTurnID]; ok {
			parents[i] = at
		}
	}
	rooted := slices.Clone(parents)
	for i := range turns {
		at, steps := i, 0
		for at >= 0 && steps <= len(turns) {
			at, steps = parents[at], steps+1
		}
		if at >= 0 {
			rooted[i] = -1
		}
	}
	return rooted
}

func (w *branchWalk) siblings(turns []int, lead string) {
	if len(turns) == 1 {
		w.chain(turns[0], lead, lead)
		return
	}
	for n, turn := range turns {
		last := n == len(turns)-1
		continuation := w.icons.sideRail + " "
		if last {
			continuation = "   "
		}
		w.chain(turn, lead+w.icons.branch(last), lead+continuation)
	}
}

func (w *branchWalk) chain(turn int, first, lead string) {
	w.items = append(w.items, treeRow(w.turns[turn], first))
	for len(w.children[turn]) == 1 {
		turn = w.children[turn][0]
		w.items = append(w.items, treeRow(w.turns[turn], lead))
	}
	if len(w.children[turn]) > 1 {
		w.siblings(w.children[turn], lead)
	}
}

func treeKind(op string) (kind, title string) {
	switch op {
	case "revertTree":
		return "revert", "Revert before a turn"
	case "forkTree":
		return "fork", "Fork at a turn"
	case "rewindTree":
		return "rewind", "Rewind to before a turn"
	}
	return "tree", "Choose the active branch"
}

func (m *model) rewindCommand() tea.Cmd {
	return m.treeCommand("rewindTree")
}

func newModelList(models []rpc.Model, activeModel, activeEffort string) *listPanel {
	list := &listPanel{kind: "model", title: "Choose a model", efforts: map[string]effortPick{}}
	for _, item := range models {
		if !item.Hidden {
			list.items = append(list.items, list.modelItem(item, sanitizeText(item.ID), activeModel, activeEffort))
		}
	}
	return list
}

func (p *listPanel) modelItem(item rpc.Model, label, activeModel, activeEffort string) listItem {
	id := sanitizeText(item.ID)
	if _, ok := p.efforts[id]; !ok && len(item.SupportedReasoningEfforts) != 0 {
		if id != activeModel {
			activeEffort = ""
		}
		p.efforts[id] = newEffortPick(item, activeEffort)
	}
	detail := sanitizeText(item.DisplayName)
	if detail == id {
		detail = ""
	}
	return listItem{id: id, label: label, detail: detail, keys: []string{sanitizeText(item.DisplayName)}, active: id == activeModel}
}

func (m *model) listQuery() string {
	if m.list.pending != "" {
		return ""
	}
	return m.input.field.value()
}

func (m *model) openAdvisorList(states []rpc.AdvisorState) {
	icons := m.iconSet()
	items := make([]listItem, 0, len(states))
	for _, state := range states {
		items = append(items, listItem{id: sanitizeText(state.Name), label: sanitizeText(state.Name) + icons.separator + sanitizeText(state.Status), detail: icons.advisorDetail(state), active: state.Status != "disabled"})
	}
	m.openList(&listPanel{kind: "advisor", title: "Advisor", items: items, efforts: map[string]effortPick{}})
}

func (icons *iconSet) advisorDetail(state rpc.AdvisorState) string {
	return fmt.Sprintf("%s%s%d notes", cmp.Or(sanitizeText(state.Model), "default model"), icons.separator, state.Notes)
}

func (m *model) toggleAdvisor(item listItem) tea.Cmd {
	m.list.err = ""
	enabled := !item.active
	params := rpc.DalgonaAdvisorSetParams{ThreadID: m.thread.id, Enabled: enabled}
	return m.call("advisorSet", "dalgona/advisor/set", params, nil, strconv.FormatBool(enabled))
}

func (m *model) chooseReview(item listItem) tea.Cmd {
	if item.id == reviewUncommitted {
		m.closeList()
		return m.reviewStart(reviewUncommitted, "")
	}
	m.list.pending = item.id
	m.list.err = ""
	m.input.field = textField{}
	return nil
}

func (m *model) sendReview() tea.Cmd {
	m.list.err = ""
	return m.reviewStart(m.list.pending, m.input.field.value())
}

func reviewLabel(target string) string {
	if role, ok := strings.CutPrefix(target, presetRolePrefix); ok {
		return "model for " + role
	}
	switch target {
	case reviewBase:
		return "branch"
	case reviewCommit:
		return "commit"
	}
	return "instructions"
}

func (m *model) reviewFailed(msg resultMsg) bool {
	if msg.op != "review" || m.list == nil || m.list.kind != "review" {
		return false
	}
	m.list.err = sanitizeText(failureCause(msg.err))
	return true
}

func (m *model) finishReview() {
	if m.list != nil && m.list.kind == "review" {
		m.closeList()
	}
}

func (m *model) finishAdvisorList() {
	if m.list != nil && m.list.kind == "advisor" {
		m.closeList()
	}
}

const (
	historyKind       = "history"
	historyHint       = "type to filter · Enter load · Delete remove · Esc close"
	historyEmpty      = "No prompt history yet."
	historyLabelBytes = 1024
)

func (m *model) openHistorySearch() {
	if m.input.mode != inputPrompt {
		return
	}
	m.openList(&listPanel{kind: historyKind, title: "History", empty: historyEmpty})
	m.rebuildHistory()
}

func historyItems(entries []historyEntry) []listItem {
	items := make([]listItem, 0, len(entries))
	for _, entry := range slices.Backward(entries) {
		items = append(items, listItem{id: strconv.FormatUint(entry.id, 10), label: historyLabel(entry.text)})
	}
	return items
}

func historyLabel(text string) string {
	if cut := historyLabelBytes; len(text) > cut {
		if !textinput.IsBoundary(text, cut) {
			cut = textinput.PrevBoundary(text, cut)
		}
		text = text[:cut]
	}
	return strings.Join(strings.FieldsFunc(textinput.DisplayLine(text), textinput.IsWhiteSpace), " ")
}

func historyID(item listItem) uint64 {
	id, err := strconv.ParseUint(item.id, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func (m *model) rebuildHistory() {
	list := m.list
	held, had := m.highlighted()
	list.items = historyItems(m.input.history.allEntries())
	list.revision = m.input.history.revision
	items := list.visible(m.listQuery())
	at := slices.IndexFunc(items, func(item listItem) bool { return had && item.id == held.id })
	if at < 0 {
		at = min(list.cursor, max(0, len(items)-1))
	}
	list.cursor = at
}

func (m *model) syncHistory() {
	if m.list != nil && m.list.kind == historyKind && m.list.revision != m.input.history.revision {
		m.rebuildHistory()
	}
}

func (m *model) loadHistory(item listItem) tea.Cmd {
	entry, ok := m.input.history.load(historyID(item))
	if !ok {
		m.rebuildHistory()
		return nil
	}
	m.input.panelDraft = nil
	m.input.composer.recall(entry.text, entry.verbatim)
	m.closeList()
	return nil
}

func (m *model) removeHistory() {
	item, ok := m.highlighted()
	if !ok {
		return
	}
	if index, found := m.input.history.indexOf(historyID(item)); found {
		m.input.history.remove(index)
	}
	m.rebuildHistory()
}
