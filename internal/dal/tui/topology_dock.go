package tui

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	subagentBatchWindow = 150 * time.Millisecond
	topologyMinCols     = 80
)

type subagentDockTickMsg struct {
	seq int
}

type topologyDiagramMsg struct {
	key     string
	diagram *diagramEntry
}

type subagentEntry struct {
	id      string
	label   string
	state   string
	summary string
	waiting bool
}

type subagentDock struct {
	workers     map[string]subagentEntry
	order       []string
	rendered    string
	dirty       bool
	timerActive bool
	tickSeq     int
}

func (m *model) syncSubagentItem(item rpc.Item, completed bool) tea.Cmd {
	if item.Type != "dynamicToolCall" || item.Tool != subagentTool {
		return nil
	}
	if completed || item.Status == "completed" || item.Status == "failed" || item.Status == "declined" {
		m.removeSubagent(item.ID)
		return nil
	}
	label := cmp.Or(toolSubject(item), sanitizeText(item.ID))
	entry := subagentEntry{
		id:      item.ID,
		label:   label,
		state:   "Working",
		summary: sanitizeText(firstLine(item.Output)),
	}
	return m.upsertSubagent(entry)
}

func (m *model) upsertSubagent(entry subagentEntry) tea.Cmd {
	d := &m.live.subagents
	if d.workers == nil {
		d.workers = make(map[string]subagentEntry)
	}
	wasEmpty := len(d.workers) == 0
	if _, exists := d.workers[entry.id]; !exists {
		d.order = append(d.order, entry.id)
	}
	d.workers[entry.id] = entry
	if entry.waiting || wasEmpty {
		m.flushSubagentDock()
		return nil
	}
	return m.scheduleSubagentFlush()
}

func (m *model) removeSubagent(id string) {
	d := &m.live.subagents
	if _, ok := d.workers[id]; !ok {
		return
	}
	delete(d.workers, id)
	d.order = slices.DeleteFunc(d.order, func(k string) bool { return k == id })
	if len(d.workers) == 0 {
		m.clearSubagentDock()
		return
	}
	m.flushSubagentDock()
}

func (m *model) noteSubagentWaiting(threadID string, waiting bool) {
	if threadID == "" || threadID == m.thread.id {
		return
	}
	d := &m.live.subagents
	if d.workers == nil {
		d.workers = make(map[string]subagentEntry)
	}
	entry, ok := d.workers[threadID]
	if !ok && !waiting {
		return
	}
	if !ok {
		entry = subagentEntry{id: threadID, label: sanitizeText(threadID), state: "Waiting"}
		d.order = append(d.order, threadID)
	}
	entry.waiting = waiting
	if waiting {
		entry.state = "Waiting"
	} else {
		entry.state = "Working"
	}
	d.workers[threadID] = entry
	m.flushSubagentDock()
}

func (m *model) clearSubagentDock() {
	d := &m.live.subagents
	d.workers = nil
	d.order = nil
	d.rendered = ""
	d.dirty = false
	d.timerActive = false
	d.tickSeq++
}

func (m *model) scheduleSubagentFlush() tea.Cmd {
	d := &m.live.subagents
	d.dirty = true
	if d.timerActive {
		return nil
	}
	d.timerActive = true
	d.tickSeq++
	seq := d.tickSeq
	return m.conn.link.scope(tea.Tick(subagentBatchWindow, func(time.Time) tea.Msg {
		return subagentDockTickMsg{seq: seq}
	}))
}

func (m *model) handleSubagentTick(msg subagentDockTickMsg) {
	d := &m.live.subagents
	if msg.seq != d.tickSeq {
		return
	}
	d.timerActive = false
	if d.dirty {
		m.flushSubagentDock()
	}
}

func (m *model) flushSubagentDock() {
	d := &m.live.subagents
	d.dirty = false
	if len(d.workers) == 0 {
		d.rendered = ""
		return
	}
	d.rendered = formatSubagentDockSummary(d.order, d.workers)
}

func formatSubagentDockSummary(order []string, workers map[string]subagentEntry) string {
	var waiting, active []subagentEntry
	for _, id := range order {
		entry, ok := workers[id]
		if !ok {
			continue
		}
		if entry.waiting {
			waiting = append(waiting, entry)
		} else {
			active = append(active, entry)
		}
	}
	ordered := slices.Concat(waiting, active)
	if len(ordered) == 0 {
		return ""
	}
	head := fmt.Sprintf("%d active", len(ordered))
	if len(waiting) > 0 {
		head = fmt.Sprintf("%d waiting · %d active", len(waiting), len(ordered))
	}
	parts := []string{head}
	for _, w := range ordered[:min(3, len(ordered))] {
		detail := cmp.Or(w.summary, w.state)
		parts = append(parts, sanitizeText(w.label)+" "+sanitizeText(detail))
	}
	return "[" + strings.Join(parts, " · ") + "]"
}

func (m *model) subagentDockRow() string {
	text := m.live.subagents.rendered
	if text == "" {
		return ""
	}
	width := terminalWidth(m.screen.width)
	th := m.screen.dockTheme()
	tone := roleDim
	if m.subagentHasWaiting() {
		tone = roleWarningText
	}
	return m.screen.fit(th.paint(tone, m.screen.fit(text, width)), width)
}

func (m *model) subagentHasWaiting() bool {
	for _, entry := range m.live.subagents.workers {
		if entry.waiting {
			return true
		}
	}
	return false
}

func (m *model) syncSubagentsFromTopology(topo *rpc.TopologyReadResult) tea.Cmd {
	if topo == nil {
		return nil
	}
	m.live.topology = topo
	active := make(map[string]subagentEntry)
	var order []string
	hasWaiting := false
	for _, node := range topo.Nodes {
		if !topologyNodeActive(node.State) {
			continue
		}
		waiting := isWaitingState(node.State)
		hasWaiting = hasWaiting || waiting
		entry := subagentEntry{
			id:      node.ID,
			label:   cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID)),
			state:   topologyStateWord(node.State),
			summary: sanitizeText(node.Summary),
			waiting: waiting,
		}
		active[node.ID] = entry
		order = append(order, node.ID)
	}
	if len(active) == 0 {
		m.clearSubagentDock()
		return nil
	}
	wasEmpty := len(m.live.subagents.workers) == 0
	m.live.subagents.workers = active
	m.live.subagents.order = order
	if hasWaiting || wasEmpty {
		m.flushSubagentDock()
		return nil
	}
	return m.scheduleSubagentFlush()
}

func topologyNodeActive(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "working", "inprogress", "in_progress", "pending", "waiting", "awaiting", "blocked":
		return true
	}
	return false
}

func isWaitingState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "waiting", "awaiting", "blocked":
		return true
	}
	return false
}

func topologyStateWord(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "working", "inprogress", "in_progress":
		return "Working"
	case "waiting", "awaiting", "blocked":
		return "Waiting"
	case "done", "completed":
		return "Done"
	case "failed", "error":
		return "Failed"
	}
	return cmp.Or(sanitizeText(state), "Pending")
}

type topologyNotification struct {
	ThreadID    string                  `json:"threadId"`
	Recipe      string                  `json:"recipe,omitzero"`
	ActiveCount int                     `json:"activeCount"`
	DoneCount   int                     `json:"doneCount"`
	FailedCount int                     `json:"failedCount"`
	D2Source    string                  `json:"d2Source"`
	Nodes       []rpc.TopologyNode      `json:"nodes"`
	Edges       []rpc.TopologyEdge      `json:"edges"`
	Topology    *rpc.TopologyReadResult `json:"topology,omitzero"`
}

func (n topologyNotification) toResult() rpc.TopologyReadResult {
	if n.Topology != nil {
		return *n.Topology
	}
	return rpc.TopologyReadResult{
		Recipe:      n.Recipe,
		ActiveCount: n.ActiveCount,
		DoneCount:   n.DoneCount,
		FailedCount: n.FailedCount,
		D2Source:    n.D2Source,
		Nodes:       n.Nodes,
		Edges:       n.Edges,
	}
}

func (m *model) applyTopologyNotification(params jsontext.Value) (tea.Cmd, error) {
	envelope, err := decodeParams[topologyNotification](params)
	if err != nil {
		return nil, err
	}
	if envelope.ThreadID != "" && !m.acceptThread(envelope.ThreadID) {
		return nil, nil
	}
	topo := envelope.toResult()
	cmd := m.syncSubagentsFromTopology(&topo)
	if m.info != nil && m.info.kind == infoAgents {
		m.info.topology = &topo
		m.info.body = m.renderAgentsBody(&topo)
	}
	return cmd, nil
}

func (m *model) agentsCommand() tea.Cmd {
	if !m.threadReady() {
		return nil
	}
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoAgents,
		title:   "Agents & Topology",
		actions: []string{"↑/↓ scroll · o topology · r refresh · Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
	})
	params := rpc.TopologyReadParams{ThreadID: m.thread.id}
	return m.infoCall("agentsRead", rpc.MethodTopologyRead, params, new(rpc.TopologyReadResult), seq)
}

func (m *model) agentsKey(key string) tea.Cmd {
	switch key {
	case "r":
		return m.agentsCommand()
	case "o":
		return m.openTopologyReview()
	}
	return nil
}

func (m *model) applyAgentsRead(msg resultMsg) tea.Cmd {
	if m.info == nil || m.info.kind != infoAgents || (msg.seq != 0 && msg.seq != m.info.seq) {
		return nil
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("Topology unavailable: %v", msg.err))
		return nil
	}
	result, ok := msg.value.(*rpc.TopologyReadResult)
	if !ok {
		m.info.err = "Topology response has an unexpected shape"
		return nil
	}
	m.info.err = ""
	m.info.topology = result
	m.info.body = m.renderAgentsBody(result)
	m.info.scroll = 0
	return m.syncSubagentsFromTopology(result)
}

func (m *model) renderAgentsBody(topo *rpc.TopologyReadResult) []string {
	th := m.screen.dockTheme()
	summary := fmt.Sprintf("%d active · %d done · %d failed", topo.ActiveCount, topo.DoneCount, topo.FailedCount)
	if topo.Recipe != "" {
		summary = sanitizeText(topo.Recipe) + " · " + summary
	}
	body := []string{th.paintBold(roleText, summary)}
	if len(topo.Nodes) == 0 {
		return append(body, "", th.paint(roleDim, "No subagents have run in this thread."))
	}
	body = append(body, "")
	for _, node := range topo.Nodes {
		body = append(body, m.renderAgentNodeLine(node))
	}
	return body
}

func (m *model) renderAgentNodeLine(node rpc.TopologyNode) string {
	th := m.screen.dockTheme()
	word := topologyStateWord(node.State)
	stateRole := topologyStateRole(word)
	label := cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID))
	if node.Role != "" {
		label += " (" + sanitizeText(node.Role) + ")"
	}
	var meta []string
	if node.Summary != "" {
		meta = append(meta, sanitizeText(node.Summary))
	}
	if len(node.Writes) > 0 {
		meta = append(meta, "writes "+sanitizeText(strings.Join(node.Writes, ", ")))
	}
	line := th.paintBold(stateRole, m.screen.pad(word, 8)) + " " + th.paint(roleText, label)
	if len(meta) > 0 {
		line += " · " + th.paint(roleDim, strings.Join(meta, " · "))
	}
	return line
}

func topologyStateRole(word string) role {
	switch word {
	case "Failed":
		return roleFailedText
	case "Waiting":
		return roleWarningText
	case "Done":
		return roleAddedText
	case "Working":
		return roleAccentText
	}
	return roleDim
}

func (m *model) openTopologyReview() tea.Cmd {
	topo := m.live.topology
	if m.info != nil && m.info.topology != nil {
		topo = m.info.topology
	}
	if topo == nil {
		m.noticef("no topology data yet; run /agents first")
		return nil
	}
	key := "topology:" + m.thread.id
	laneLines := renderTopologyLaneTree(topo)
	sourceLines := topologySourceLines(topo)
	diag := &diagramEntry{
		kind:        "d2",
		source:      topo.D2Source,
		boxLines:    laneLines,
		sourceLines: sourceLines,
		mode:        diagramModeBoxArt,
	}
	snapshot := newEntry(key, laneLines)
	snapshot.title = "Topology"
	snapshot.diagram = diag
	m.review = &reviewState{live: &snapshot}
	m.setReviewEntry(len(m.reviewEntries()) - 1)
	if !m.shouldRenderTopologyImage(topo.D2Source) {
		return nil
	}
	return m.renderTopologyDiagram(key, topo.D2Source, laneLines, sourceLines)
}

func (m *model) shouldRenderTopologyImage(d2Source string) bool {
	if strings.TrimSpace(d2Source) == "" || m.screen.width < topologyMinCols {
		return false
	}
	if diagram.ImageProto(m.screen.imgProto) == diagram.ProtoNone {
		return false
	}
	return !m.inRemoteOrMux()
}

func (m *model) inRemoteOrMux() bool {
	for _, key := range []string{"SSH_CONNECTION", "SSH_TTY", "TMUX", "STY"} {
		if m.envValue(key) != "" {
			return true
		}
	}
	return false
}

func (m *model) envValue(key string) string {
	if len(m.screen.env) > 0 {
		prefix := key + "="
		for _, entry := range m.screen.env {
			if value, ok := strings.CutPrefix(entry, prefix); ok {
				return value
			}
		}
		return ""
	}
	return os.Getenv(key)
}

func (m *model) renderTopologyDiagram(key, source string, laneLines, sourceLines []string) tea.Cmd {
	renderer := m.diagramRenderer()
	req := m.diagramRequest(block{diagram: "d2", text: source})
	return m.conn.link.scope(func() tea.Msg {
		res, err := renderer.Render(context.Background(), req)
		if err != nil {
			return topologyDiagramMsg{key: key}
		}
		imageLines, itermSeq := splitDiagramImage(req.Proto, res.ImageLines)
		if len(imageLines) == 0 {
			return topologyDiagramMsg{key: key}
		}
		diag := &diagramEntry{
			kind:        "d2",
			source:      source,
			boxLines:    laneLines,
			imageLines:  imageLines,
			kittyUpload: res.KittyUpload,
			itermSeq:    itermSeq,
			kittyID:     res.KittyID,
			imageProto:  req.Proto,
			sourceLines: sourceLines,
			mode:        diagramModeImage,
		}
		return topologyDiagramMsg{key: key, diagram: diag}
	})
}

func (m *model) applyTopologyDiagram(msg topologyDiagramMsg) {
	if msg.diagram == nil || m.review == nil || m.review.live == nil || m.review.live.key != msg.key {
		return
	}
	if m.screen.width < topologyMinCols || m.inRemoteOrMux() {
		return
	}
	if msg.diagram.kittyUpload != "" {
		m.out.kittyGen++
		msg.diagram.kittyGen = m.out.kittyGen
	}
	m.review.live.diagram = msg.diagram
	m.fitReview()
}

func topologySourceLines(topo *rpc.TopologyReadResult) []string {
	if strings.TrimSpace(topo.D2Source) == "" {
		return renderTopologyLaneTree(topo)
	}
	return gutterCard(append([]string{"topology d2 · source"}, strings.Split(topo.D2Source, "\n")...))
}

func renderTopologyLaneTree(topo *rpc.TopologyReadResult) []string {
	head := fmt.Sprintf("Topology · %d active · %d done · %d failed", topo.ActiveCount, topo.DoneCount, topo.FailedCount)
	if topo.Recipe != "" {
		head = fmt.Sprintf("Topology %s · %d active · %d done · %d failed", sanitizeText(topo.Recipe), topo.ActiveCount, topo.DoneCount, topo.FailedCount)
	}
	lines := []string{head}
	if len(topo.Nodes) == 0 {
		return append(lines, "└─ (no nodes)")
	}
	for i, node := range topo.Nodes {
		connector := branchNext
		if i == len(topo.Nodes)-1 && len(topo.Edges) == 0 {
			connector = branchLast
		}
		lines = append(lines, formatTopologyTreeNode(connector, node))
	}
	if len(topo.Edges) > 0 {
		lines = append(lines, "Edges")
		for i, edge := range topo.Edges {
			connector := branchNext
			if i == len(topo.Edges)-1 {
				connector = branchLast
			}
			lines = append(lines, fmt.Sprintf("%s%s -> %s (%s)", connector, sanitizeText(edge.From), sanitizeText(edge.To), sanitizeText(edge.Kind)))
		}
	}
	return gutterCard(lines)
}

func formatTopologyTreeNode(connector string, node rpc.TopologyNode) string {
	label := cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID))
	word := topologyStateWord(node.State)
	var parts []string
	if node.Role != "" {
		parts = append(parts, sanitizeText(node.Role))
	}
	if node.Summary != "" {
		parts = append(parts, sanitizeText(node.Summary))
	}
	if len(node.Writes) > 0 {
		parts = append(parts, "writes "+sanitizeText(strings.Join(node.Writes, ", ")))
	}
	line := fmt.Sprintf("%s[%s] %s", connector, word, label)
	if len(parts) > 0 {
		line += " · " + strings.Join(parts, " · ")
	}
	return line
}
