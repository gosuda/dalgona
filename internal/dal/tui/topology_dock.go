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
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	subagentBatchWindow = 150 * time.Millisecond
	topologyMinCols     = 80
)

type agentsViewTab int

const (
	agentsTabCards agentsViewTab = iota
	agentsTabGraph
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
	failed  bool
}

type subagentDock struct {
	workers     map[string]subagentEntry
	order       []string
	waiting     int
	working     int
	failed      int
	rendered    string
	dirty       bool
	timerActive bool
	tickSeq     int
}

type topologyWave struct {
	number int
	nodes  []rpc.TopologyNode
}

func (m *model) syncSubagentItem(item rpc.Item, completed bool) tea.Cmd {
	if item.Type != "dynamicToolCall" || item.Tool != subagentTool {
		return nil
	}
	if item.Status == "failed" {
		return m.upsertSubagent(subagentEntry{
			id:      item.ID,
			label:   cmp.Or(toolSubject(item), sanitizeText(item.ID)),
			state:   uilanguage.Failed.Label().Word,
			summary: sanitizeText(firstLine(item.Output)),
			failed:  true,
		})
	}
	if completed || item.Status == "completed" || item.Status == "declined" {
		m.removeSubagent(item.ID)
		return nil
	}
	return m.upsertSubagent(subagentEntry{
		id:      item.ID,
		label:   cmp.Or(toolSubject(item), sanitizeText(item.ID)),
		state:   uilanguage.Working.Label().Word,
		summary: sanitizeText(firstLine(item.Output)),
	})
}

func (m *model) upsertSubagent(entry subagentEntry) tea.Cmd {
	d := &m.live.subagents
	if d.workers == nil {
		d.workers = make(map[string]subagentEntry)
	}
	prevRendered, prevWaiting, prevFailed := d.rendered, d.waiting, d.failed
	if _, exists := d.workers[entry.id]; !exists {
		d.order = append(d.order, entry.id)
	}
	d.workers[entry.id] = entry
	return m.commitSubagentMutation(prevRendered, prevWaiting, prevFailed)
}

func (m *model) commitSubagentMutation(prevRendered string, prevWaiting, prevFailed int) tea.Cmd {
	d := &m.live.subagents
	waiting, working, failed := countSubagents(d.order, d.workers)
	next := formatAgentsCapsule(waiting, working, failed)
	if next == prevRendered && waiting == d.waiting && working == d.working && failed == d.failed {
		return nil
	}
	if prevRendered == "" || waiting > prevWaiting || failed > prevFailed {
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
		entry = subagentEntry{id: threadID, label: sanitizeText(threadID)}
		d.order = append(d.order, threadID)
	}
	entry.waiting = waiting
	entry.failed = false
	entry.state = uilanguage.Working.Label().Word
	if waiting {
		entry.state = uilanguage.Waiting.Label().Word
	}
	d.workers[threadID] = entry
	m.flushSubagentDock()
}

func (m *model) clearSubagentDock() {
	d := &m.live.subagents
	d.workers = nil
	d.order = nil
	d.waiting = 0
	d.working = 0
	d.failed = 0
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
	d.waiting, d.working, d.failed = countSubagents(d.order, d.workers)
	d.rendered = formatAgentsCapsule(d.waiting, d.working, d.failed)
}

func countSubagents(order []string, workers map[string]subagentEntry) (waiting, working, failed int) {
	for _, id := range order {
		entry, ok := workers[id]
		if !ok {
			continue
		}
		switch {
		case entry.failed:
			failed++
		case entry.waiting:
			waiting++
		default:
			working++
		}
	}
	return waiting, working, failed
}

func formatAgentsCapsule(waiting, working, failed int) string {
	if waiting == 0 && working == 0 && failed == 0 {
		return ""
	}
	parts := []string{
		"Agents",
		countText(waiting, "waiting"),
		countText(working, "working"),
	}
	if failed > 0 {
		parts = append(parts, countText(failed, "failed"))
	}
	return strings.Join(parts, " · ")
}

func (m *model) bandAgents() segment {
	d := &m.live.subagents
	item := segment{id: "agents", text: m.agentsCapsuleText()}
	if m.screen.width < topologyMinCols {
		return item
	}
	item.full = fmt.Sprintf("Agents %3s %s %3s %s %3s %s",
		numberText(d.working), uilanguage.Working.Label().Word,
		numberText(d.waiting), uilanguage.Waiting.Label().Word,
		numberText(d.failed), uilanguage.Failed.Label().Word)
	item.cells = m.screen.cells(item.text)
	if cells := m.screen.cells(item.full); cells <= item.cells {
		item.text, item.full, item.cells = item.full, "", cells
	}
	return item
}

func (m *model) agentsCapsuleText() string {
	return m.iconSet().hint(m.live.subagents.rendered)
}

func (m *model) syncSubagentsFromTopology(topo *rpc.TopologyReadResult) tea.Cmd {
	if topo == nil {
		return nil
	}
	m.live.topology = topo
	entries, order := collectTopologyDockEntries(topo.Nodes)
	if len(entries) == 0 {
		m.clearSubagentDock()
		return nil
	}
	d := &m.live.subagents
	prevRendered, prevWaiting, prevFailed := d.rendered, d.waiting, d.failed
	d.workers = entries
	d.order = order
	return m.commitSubagentMutation(prevRendered, prevWaiting, prevFailed)
}

func collectTopologyDockEntries(nodes []rpc.TopologyNode) (map[string]subagentEntry, []string) {
	entries := make(map[string]subagentEntry)
	var order []string
	for _, node := range nodes {
		if node.Role == "root" {
			continue
		}
		entry, ok := topologyDockEntry(node)
		if !ok {
			continue
		}
		entries[node.ID] = entry
		order = append(order, node.ID)
	}
	return entries, order
}

func topologyDockEntry(node rpc.TopologyNode) (subagentEntry, bool) {
	state := uilanguage.Topology(strings.ToLower(strings.TrimSpace(node.State)))
	if state != uilanguage.Working && state != uilanguage.Waiting && state != uilanguage.Failed {
		return subagentEntry{}, false
	}
	return subagentEntry{
		id:      node.ID,
		label:   cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID)),
		state:   state.Label().Word,
		summary: sanitizeText(node.Summary),
		waiting: state == uilanguage.Waiting,
		failed:  state == uilanguage.Failed,
	}, true
}

func topologyStateWord(state string) string {
	return cmp.Or(uilanguage.Topology(strings.ToLower(strings.TrimSpace(state))).Label().Word, "Unknown")
}

func (m *model) applyTopologyNotification(params jsontext.Value) (tea.Cmd, error) {
	event, err := decodeTopologyUpdated(params)
	if err != nil {
		return nil, err
	}
	if event.ThreadID != "" && !m.acceptThread(event.ThreadID) {
		return nil, nil
	}
	topo := rpc.TopologyReadResult(event.TopologyPayload)
	cmd := m.syncSubagentsFromTopology(&topo)
	if m.info != nil && m.info.kind == infoAgents {
		m.info.topology = &topo
		m.refreshAgentsPanel()
	}
	return cmd, nil
}

func (m *model) agentsCommand() tea.Cmd {
	if !m.threadReady() {
		return nil
	}
	m.live.agentsTab = agentsTabCards
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoAgents,
		title:   "Agents & Topology",
		actions: []string{"Tab cards/graph · ↑/↓ scroll · o full graph · r refresh · Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
	})
	params := rpc.TopologyReadParams{ThreadID: m.thread.id}
	return m.callSeq(seq, "agentsRead", rpc.MethodTopologyRead, params, new(rpc.TopologyReadResult))
}

func (m *model) agentsKey(key string) tea.Cmd {
	switch key {
	case "r":
		return m.agentsCommand()
	case "o":
		return m.openTopologyReview()
	case "tab":
		return m.switchAgentsTab(1 - m.live.agentsTab)
	case "g":
		return m.switchAgentsTab(agentsTabGraph)
	case "c":
		return m.switchAgentsTab(agentsTabCards)
	}
	return nil
}

func (m *model) switchAgentsTab(tab agentsViewTab) tea.Cmd {
	if m.live.agentsTab == tab {
		return nil
	}
	m.live.agentsTab = tab
	if m.info != nil && m.info.kind == infoAgents {
		m.info.scroll = 0
		m.refreshAgentsPanel()
	}
	return nil
}

func (m *model) refreshAgentsPanel() {
	if m.info == nil || m.info.kind != infoAgents || m.info.topology == nil {
		return
	}
	m.info.body = m.renderAgentsBody(m.info.topology)
}

func (m *model) applyAgentsRead(msg resultMsg) tea.Cmd {
	result, ok := decodeInfoReply[rpc.TopologyReadResult](m, infoAgents, msg, "Topology unavailable", "Topology")
	if !ok {
		return nil
	}
	m.info.topology = result
	m.info.body = m.renderAgentsBody(result)
	m.info.scroll = 0
	return m.syncSubagentsFromTopology(result)
}

func (m *model) renderAgentsBody(topo *rpc.TopologyReadResult) []string {
	switch m.live.agentsTab {
	case agentsTabCards:
		return m.renderAgentsCardsBody(topo)
	case agentsTabGraph:
		return m.renderAgentsGraphBody(topo)
	}
	return m.renderAgentsCardsBody(topo)
}

func (m *model) renderAgentsHeader(topo *rpc.TopologyReadResult) string {
	th := m.screen.dockTheme()
	tabs := th.paintBold(roleText, "[Cards]") + " " + th.paint(roleDim, "Graph")
	if m.live.agentsTab == agentsTabGraph {
		tabs = th.paint(roleDim, "Cards") + " " + th.paintBold(roleText, "[Graph]")
	}
	icons := m.iconSet()
	return tabs + icons.separator + th.paint(roleDim, icons.topologySummary(topo))
}

func (icons *iconSet) topologySummary(topo *rpc.TopologyReadResult) string {
	sep := icons.separator
	summary := fmt.Sprintf("%d active%s%d done%s%d failed", topo.ActiveCount, sep, topo.DoneCount, sep, topo.FailedCount)
	if topo.Recipe != "" {
		summary = sanitizeText(topo.Recipe) + sep + summary
	}
	return summary
}

func (m *model) renderAgentsCardsBody(topo *rpc.TopologyReadResult) []string {
	th := m.screen.dockTheme()
	body := []string{m.renderAgentsHeader(topo)}
	waves := groupTopologyWaves(topo)
	if len(waves) == 0 {
		return append(body, "", th.paint(roleDim, "No subagents have run in this thread."))
	}
	for _, wave := range waves {
		body = append(body, "", m.renderWaveHeader(wave))
		for _, node := range wave.nodes {
			body = append(body, m.renderAgentCard(node)...)
		}
	}
	return body
}

func (m *model) renderWaveHeader(wave topologyWave) string {
	th := m.screen.dockTheme()
	label := fmt.Sprintf("Wave %d", wave.number)
	meta := pluralText(len(wave.nodes), "agent")
	return th.paintBold(roleText, label) + m.iconSet().separator + th.paint(roleDim, meta)
}

func (m *model) renderAgentCard(node rpc.TopologyNode) []string {
	th := m.screen.dockTheme()
	width := panelBodyWidth(&m.screen)
	word := topologyStateWord(node.State)
	stateCell := paintTopologyState(th, m.screen.pad(word, 8), word)
	title := cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID))
	if node.Role != "" {
		title += " (" + sanitizeText(node.Role) + ")"
	}
	line1 := stateCell + " " + th.paint(roleText, title)
	if dur := formatNodeDuration(node.DurationMs); dur != "" {
		line1 += m.iconSet().separator + th.paint(roleDim, dur)
	}
	line2 := th.paint(roleDim, "  model "+cmp.Or(sanitizeText(node.Model), "default")+m.iconSet().separator+"needs "+formatNodeList(node.Needs, "none"))
	line3 := th.paint(roleDim, "  writes "+formatNodeList(node.Writes, "read-only"))
	line4 := m.renderAgentSummaryLine(word, node.Summary)
	return []string{
		m.screen.fit(line1, width),
		m.screen.fit(line2, width),
		m.screen.fit(line3, width),
		m.screen.fit(line4, width),
	}
}

func (m *model) renderAgentSummaryLine(word, summary string) string {
	th := m.screen.dockTheme()
	clean := sanitizeText(firstLine(summary))
	if clean == "" {
		return th.paint(roleDim, "  No summary yet")
	}
	if word == uilanguage.Failed.Label().Word {
		return th.paintBold(roleFailedText, "  "+clean)
	}
	return th.paint(roleText, "  "+clean)
}

func paintTopologyState(th theme, padded, word string) string {
	switch word {
	case uilanguage.Failed.Label().Word:
		return th.paintBold(roleFailedText, padded)
	case uilanguage.Working.Label().Word:
		return th.paintBold(roleText, padded)
	default:
		return th.paint(roleDim, padded)
	}
}

func formatNodeDuration(durationMs int64) string {
	if durationMs <= 0 {
		return ""
	}
	return formatElapsed(time.Duration(durationMs) * time.Millisecond)
}

func formatNodeList(items []string, fallback string) string {
	if len(items) == 0 {
		return fallback
	}
	clean := make([]string, 0, len(items))
	for _, item := range items {
		if text := sanitizeText(item); text != "" {
			clean = append(clean, text)
		}
	}
	if len(clean) == 0 {
		return fallback
	}
	return strings.Join(clean, ", ")
}

func (m *model) renderAgentsGraphBody(topo *rpc.TopologyReadResult) []string {
	th := m.screen.dockTheme()
	width := panelBodyWidth(&m.screen)
	body := []string{
		m.renderAgentsHeader(topo),
		m.screen.fit(th.paint(roleDim, m.topologyGraphStatus(topo.D2Source)), width),
		"",
	}
	for _, line := range m.iconSet().renderTopologyWaveLaneLines(topo) {
		body = append(body, m.screen.fit(line, width))
	}
	return body
}

func (m *model) topologyGraphStatus(d2Source string) string {
	icons := m.iconSet()
	lanes := "Unicode wave lanes"
	if icons.ascii {
		lanes = "ASCII wave lanes"
	}
	if m.screen.width < topologyMinCols {
		return "Fallback (<80 cols)" + icons.separator + lanes
	}
	if m.inRemoteOrMux() {
		return "Fallback (SSH/tmux)" + icons.separator + lanes
	}
	if m.shouldRenderTopologyImage(d2Source) {
		return "Graph" + icons.separator + "local >=80 cols" + icons.separator + "press o or Ctrl+O for D2 image"
	}
	return "Graph" + icons.separator + "local >=80 cols" + icons.separator + lanes
}

func groupTopologyWaves(topo *rpc.TopologyReadResult) []topologyWave {
	workers := workerTopologyNodes(topo.Nodes)
	if len(workers) == 0 {
		return nil
	}
	deps := buildTopologyDeps(workers, topo.Edges)
	memo := make(map[string]int, len(workers))
	byWave := make(map[int][]rpc.TopologyNode)
	for _, node := range workers {
		w := resolveNodeWave(node.ID, deps, memo, make(map[string]bool))
		byWave[w] = append(byWave[w], node)
	}
	numbers := make([]int, 0, len(byWave))
	for num := range byWave {
		numbers = append(numbers, num)
	}
	slices.Sort(numbers)
	waves := make([]topologyWave, 0, len(numbers))
	for _, num := range numbers {
		waves = append(waves, topologyWave{number: num, nodes: byWave[num]})
	}
	return waves
}

func workerTopologyNodes(nodes []rpc.TopologyNode) []rpc.TopologyNode {
	workers := make([]rpc.TopologyNode, 0, len(nodes))
	for _, node := range nodes {
		if node.Role == "root" {
			continue
		}
		workers = append(workers, node)
	}
	return workers
}

func buildTopologyDeps(workers []rpc.TopologyNode, edges []rpc.TopologyEdge) map[string][]string {
	known := make(map[string]bool, len(workers))
	for _, node := range workers {
		known[node.ID] = true
	}
	deps := make(map[string][]string, len(workers))
	addNodeNeeds(deps, known, workers)
	addEdgeDeps(deps, known, edges)
	return deps
}

func addNodeNeeds(deps map[string][]string, known map[string]bool, workers []rpc.TopologyNode) {
	for _, node := range workers {
		for _, need := range node.Needs {
			if known[need] && need != node.ID {
				deps[node.ID] = appendUnique(deps[node.ID], need)
			}
		}
	}
}

func addEdgeDeps(deps map[string][]string, known map[string]bool, edges []rpc.TopologyEdge) {
	for _, edge := range edges {
		if edge.Kind == "mail" || edge.From == edge.To {
			continue
		}
		if known[edge.From] && known[edge.To] {
			deps[edge.To] = appendUnique(deps[edge.To], edge.From)
		}
	}
}

func appendUnique(list []string, value string) []string {
	if slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}

func resolveNodeWave(id string, deps map[string][]string, memo map[string]int, visiting map[string]bool) int {
	if wave, ok := memo[id]; ok {
		return wave
	}
	if visiting[id] {
		return 1
	}
	visiting[id] = true
	wave := 1
	for _, dep := range deps[id] {
		wave = max(wave, resolveNodeWave(dep, deps, memo, visiting)+1)
	}
	delete(visiting, id)
	memo[id] = wave
	return wave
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
	laneLines := m.iconSet().renderTopologyLaneTree(topo)
	sourceLines := m.iconSet().topologySourceLines(topo.D2Source, laneLines)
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
		return m.screen.env.Getenv(key)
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

func (icons *iconSet) topologySourceLines(d2Source string, fallback []string) []string {
	if strings.TrimSpace(d2Source) == "" {
		return fallback
	}
	return gutterCard(append([]string{"topology d2" + icons.separator + "source"}, strings.Split(d2Source, "\n")...))
}

func (icons *iconSet) renderTopologyLaneTree(topo *rpc.TopologyReadResult) []string {
	head := "Topology" + icons.separator + icons.topologySummary(topo)
	return gutterCard(append([]string{head}, icons.renderTopologyWaveLaneLines(topo)...))
}

func (icons *iconSet) renderTopologyWaveLaneLines(topo *rpc.TopologyReadResult) []string {
	waves := groupTopologyWaves(topo)
	if len(waves) == 0 {
		return []string{icons.branch(true) + "(no nodes)"}
	}
	var lines []string
	for _, wave := range waves {
		lines = append(lines, fmt.Sprintf("Wave %d", wave.number))
		for i, node := range wave.nodes {
			connector := icons.branch(i == len(wave.nodes)-1)
			lines = append(lines, icons.formatTopologyTreeNode(connector, node))
		}
	}
	if len(topo.Edges) > 0 {
		lines = append(lines, "Edges")
		for i, edge := range topo.Edges {
			connector := icons.branch(i == len(topo.Edges)-1)
			lines = append(lines, fmt.Sprintf("%s%s -> %s (%s)", connector, sanitizeText(edge.From), sanitizeText(edge.To), sanitizeText(edge.Kind)))
		}
	}
	return lines
}

func (icons *iconSet) formatTopologyTreeNode(connector string, node rpc.TopologyNode) string {
	label := cmp.Or(sanitizeText(node.Label), sanitizeText(node.ID))
	word := topologyStateWord(node.State)
	var parts []string
	if node.Role != "" {
		parts = append(parts, sanitizeText(node.Role))
	}
	if dur := formatNodeDuration(node.DurationMs); dur != "" {
		parts = append(parts, dur)
	}
	if node.Summary != "" {
		parts = append(parts, sanitizeText(node.Summary))
	}
	if len(node.Writes) > 0 {
		parts = append(parts, "writes "+sanitizeText(strings.Join(node.Writes, ", ")))
	}
	line := fmt.Sprintf("%s[%s] %s", connector, word, label)
	if len(parts) > 0 {
		line += icons.separator + strings.Join(parts, icons.separator)
	}
	return line
}
