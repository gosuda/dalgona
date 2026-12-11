package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type TopologyNode struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Role       string   `json:"role"`
	Model      string   `json:"model"`
	State      string   `json:"state"`
	Needs      []string `json:"needs"`
	Writes     []string `json:"writes"`
	Summary    string   `json:"summary"`
	DurationMs int64    `json:"durationMs"`
}

type TopologyEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type TopologySnapshot struct {
	Recipe      string         `json:"recipe"`
	ActiveCount int            `json:"activeCount"`
	DoneCount   int            `json:"doneCount"`
	FailedCount int            `json:"failedCount"`
	D2Source    string         `json:"d2Source"`
	Nodes       []TopologyNode `json:"nodes"`
	Edges       []TopologyEdge `json:"edges"`
}

func (s TopologySnapshot) Clone() TopologySnapshot {
	nodes := make([]TopologyNode, len(s.Nodes))
	for i, node := range s.Nodes {
		nodes[i] = cloneTopologyNode(node)
	}
	s.Nodes = nodes
	s.Edges = slices.Clone(s.Edges)
	return s
}

func (t *Thread) Topology(ctx context.Context) (TopologySnapshot, error) {
	return t.TopologySnapshot(ctx)
}

func (t *Thread) TopologySnapshot(ctx context.Context) (TopologySnapshot, error) {
	v, err := t.topologyView(ctx)
	if err != nil {
		return TopologySnapshot{}, err
	}
	return t.host.buildTopologySnapshot(ctx, t.id, t.created, v)
}

func (h *Host) TopologySnapshot(ctx context.Context, threadID string) (TopologySnapshot, error) {
	if threadID == "" {
		return TopologySnapshot{}, errors.New("agent: thread id is required")
	}
	if err := ctx.Err(); err != nil {
		return TopologySnapshot{}, context.Cause(ctx)
	}
	if h.isClosed() {
		return TopologySnapshot{}, hostClosedError()
	}
	if thread, ok := h.loadedThread(threadID); ok {
		return thread.TopologySnapshot(ctx)
	}
	loaded, err := h.load(threadID)
	if err != nil {
		return TopologySnapshot{}, err
	}
	return h.buildTopologySnapshot(ctx, threadID, loaded.created, topologyView{records: loaded.records, state: loaded.state})
}

type topologyView struct {
	records   []event.Seqd
	state     event.State
	busy      bool
	questions int
}

func (t *Thread) topologyView(ctx context.Context) (topologyView, error) {
	return ask(ctx, t, func(a *actor) topologyView {
		return topologyView{
			records:   a.records,
			state:     a.state,
			busy:      a.busy,
			questions: len(a.questions),
		}
	})
}

type liveThreadState struct {
	status Status
	name   string
	model  string
}

func (t *Thread) liveState(ctx context.Context) (liveThreadState, bool) {
	st, err := ask(ctx, t, func(a *actor) liveThreadState {
		settings := a.t.host.effectiveSettings(a.t.created, a.records, a.t.host.Config())
		return liveThreadState{
			status: Status{
				State:         a.state.Status,
				Busy:          a.busy,
				Closing:       a.closing,
				AutoContinue:  a.autoContinue,
				Head:          a.head(),
				Turn:          a.state.TurnID,
				Subscribers:   len(a.subs),
				Questions:     len(a.questions),
				OutputDropped: a.t.output.dropped.Load(),
			},
			name:  a.state.Name,
			model: settings.Model,
		}
	})
	return st, err == nil
}

func (h *Host) buildTopologySnapshot(ctx context.Context, threadID string, created event.SessionCreated, v topologyView) (TopologySnapshot, error) {
	path := event.ActivePath(v.records)
	settings := h.effectiveSettings(created, v.records, h.Config())
	openChildren, meta := h.topologyChildInputs(threadID, spawnedChildIDs(path))
	live, err := collectLiveThreadStates(ctx, openChildren)
	if err != nil {
		return TopologySnapshot{}, err
	}
	root := TopologyNode{
		ID:    threadID,
		Label: cmp.Or(v.state.Name, threadID),
		Role:  "root",
		Model: settings.Model,
		State: liveThreadStatusState(v.state.Status, v.busy, v.questions),
	}
	nodes, edges := assembleTopologyGraph(topologyBuildInputs{
		threadID:     threadID,
		root:         root,
		path:         path,
		openChildren: openChildren,
		completed:    completedCallsByID(path),
		live:         live,
		meta:         meta,
	})
	activeCount, doneCount, failedCount := CountTopologyNodes(nodes)
	snap := TopologySnapshot{
		ActiveCount: activeCount,
		DoneCount:   doneCount,
		FailedCount: failedCount,
		Nodes:       nodes,
		Edges:       edges,
	}
	snap.D2Source = RenderTopologyD2(snap)
	return snap, nil
}

func spawnedChildIDs(path []event.Seqd) []string {
	var ids []string
	for _, item := range path {
		if spawned, ok := item.Event.(event.ChildSpawned); ok && spawned.ChildID != "" {
			ids = append(ids, spawned.ChildID)
		}
	}
	return ids
}

func (h *Host) topologyChildInputs(parentID string, spawnedIDs []string) ([]*Thread, map[string]ThreadInfo) {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	if h.closed {
		return nil, nil
	}
	children := h.openChildrenLocked(parentID)
	meta := h.childMetaLocked(spawnedIDs, children)
	return children, meta
}

func (h *Host) openChildrenLocked(parentID string) []*Thread {
	var children []*Thread
	for _, thread := range h.threads {
		if thread.created.Parent == parentID && thread.created.Advisor == "" && !thread.isClosing() {
			children = append(children, thread)
		}
	}
	slices.SortFunc(children, func(a, b *Thread) int { return cmp.Compare(a.id, b.id) })
	return children
}

func (h *Host) childMetaLocked(spawnedIDs []string, children []*Thread) map[string]ThreadInfo {
	meta := make(map[string]ThreadInfo, len(spawnedIDs)+len(children))
	for _, id := range spawnedIDs {
		if info, ok := h.sessions[id]; ok {
			meta[id] = info
		}
	}
	for _, child := range children {
		if info, ok := h.sessions[child.id]; ok {
			meta[child.id] = info
		}
	}
	return meta
}

func collectLiveThreadStates(ctx context.Context, children []*Thread) (map[string]liveThreadState, error) {
	if len(children) == 0 {
		return nil, nil
	}
	out := make(map[string]liveThreadState, len(children))
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}
		if st, ok := child.liveState(ctx); ok {
			out[child.id] = st
		}
	}
	return out, nil
}

type topologyBuildInputs struct {
	threadID     string
	root         TopologyNode
	path         []event.Seqd
	openChildren []*Thread
	completed    map[string]event.ToolCompleted
	live         map[string]liveThreadState
	meta         map[string]ThreadInfo
}

type topologyGraphAcc struct {
	nodes     []TopologyNode
	edges     []TopologyEdge
	seenNodes map[string]bool
	seenEdges map[TopologyEdge]bool
}

func assembleTopologyGraph(in topologyBuildInputs) ([]TopologyNode, []TopologyEdge) {
	acc := topologyGraphAcc{
		nodes:     []TopologyNode{in.root},
		edges:     make([]TopologyEdge, 0),
		seenNodes: map[string]bool{in.threadID: true},
		seenEdges: make(map[TopologyEdge]bool),
	}
	acc.addPathEvents(in)
	acc.addOpenChildren(in)
	return acc.nodes, acc.edges
}

func (a *topologyGraphAcc) addEdge(edge TopologyEdge) {
	if a.seenEdges[edge] {
		return
	}
	a.seenEdges[edge] = true
	a.edges = append(a.edges, edge)
}

func (a *topologyGraphAcc) addPathEvents(in topologyBuildInputs) {
	for _, item := range in.path {
		switch value := item.Event.(type) {
		case event.ChildSpawned:
			if a.seenNodes[value.ChildID] {
				continue
			}
			a.seenNodes[value.ChildID] = true
			a.nodes = append(a.nodes, buildSpawnedChildNode(in.threadID, value, in))
			a.addEdge(TopologyEdge{From: in.threadID, To: value.ChildID, Kind: "spawn"})
		case event.MailReceived:
			from := value.Message.From.AgentID
			if from != "" && from != in.threadID {
				a.addEdge(TopologyEdge{From: from, To: in.threadID, Kind: "mail"})
			}
		}
	}
}

func (a *topologyGraphAcc) addOpenChildren(in topologyBuildInputs) {
	for _, child := range in.openChildren {
		if a.seenNodes[child.id] {
			continue
		}
		a.seenNodes[child.id] = true
		a.nodes = append(a.nodes, buildOpenChildNode(in.threadID, child.id, in))
		a.addEdge(TopologyEdge{From: in.threadID, To: child.id, Kind: "spawn"})
	}
}

func completedCallsByID(path []event.Seqd) map[string]event.ToolCompleted {
	out := make(map[string]event.ToolCompleted)
	for _, item := range path {
		if done, ok := item.Event.(event.ToolCompleted); ok {
			out[done.CallID] = done
		}
	}
	return out
}

func buildSpawnedChildNode(parentID string, spawned event.ChildSpawned, in topologyBuildInputs) TopologyNode {
	info := in.meta[spawned.ChildID]
	ls, hasLive := in.live[spawned.ChildID]
	node := TopologyNode{
		ID:         spawned.ChildID,
		Label:      cmp.Or(ls.name, info.Name, spawned.ChildID),
		Role:       "worker",
		Model:      cmp.Or(ls.model, info.Model),
		State:      spawnedChildState(spawned.CallID, info, ls, hasLive, in.completed),
		Needs:      []string{parentID},
		DurationMs: threadDurationMs(info),
	}
	if done, finished := in.completed[spawned.CallID]; finished {
		node.Summary = singleLinePreview(done.Output, stubFirstLineLimit)
	}
	return node
}

func spawnedChildState(callID string, info ThreadInfo, ls liveThreadState, hasLive bool, completed map[string]event.ToolCompleted) string {
	if done, finished := completed[callID]; finished {
		if done.OK {
			return "done"
		}
		return "failed"
	}
	if hasLive {
		return liveSpawnedChildState(ls)
	}
	if info.Damaged {
		return "failed"
	}
	return "running"
}

func buildOpenChildNode(parentID, childID string, in topologyBuildInputs) TopologyNode {
	info := in.meta[childID]
	ls, hasLive := in.live[childID]
	state := "done"
	if hasLive {
		state = liveThreadStatusState(ls.status.State, ls.status.Busy, ls.status.Questions)
	} else if info.Damaged {
		state = "failed"
	}
	return TopologyNode{
		ID:         childID,
		Label:      cmp.Or(ls.name, info.Name, childID),
		Role:       "worker",
		Model:      cmp.Or(ls.model, info.Model),
		State:      state,
		Needs:      []string{parentID},
		DurationMs: threadDurationMs(info),
	}
}

func threadDurationMs(info ThreadInfo) int64 {
	if !info.Created.IsZero() && !info.Updated.IsZero() && info.Updated.After(info.Created) {
		return info.Updated.Sub(info.Created).Milliseconds()
	}
	return 0
}

func topologyThreadState(status event.Status) string {
	return liveThreadStatusState(status, false, 0)
}

func liveThreadStatusState(status event.Status, busy bool, questions int) string {
	switch status {
	case event.StatusAwaitingApproval:
		return "waiting"
	case event.StatusTurnRunning:
		if questions > 0 {
			return "waiting"
		}
		return "running"
	case event.StatusDamaged:
		return "failed"
	case event.StatusIdle:
		if busy {
			return "running"
		}
		return "done"
	default:
		return "done"
	}
}

func liveSpawnedChildState(ls liveThreadState) string {
	switch ls.status.State {
	case event.StatusAwaitingApproval:
		return "waiting"
	case event.StatusTurnRunning:
		if ls.status.Questions > 0 {
			return "waiting"
		}
		return "running"
	case event.StatusDamaged:
		return "failed"
	case event.StatusIdle:
		return "running"
	default:
		return "running"
	}
}

func CountTopologyNodes(nodes []TopologyNode) (active, done, failed int) {
	for _, node := range nodes {
		if node.Role == "root" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(node.State)) {
		case "running", "working", "waiting", "pending":
			active++
		case "failed", "error":
			failed++
		case "done", "completed":
			done++
		}
	}
	return active, done, failed
}

func MergeTopology(base, extra TopologySnapshot) TopologySnapshot {
	nodes := mergeTopologyNodes(base.Nodes, extra.Nodes)
	edges := mergeTopologyEdges(base.Edges, extra.Edges)
	active, done, failed := CountTopologyNodes(nodes)
	merged := TopologySnapshot{
		Recipe:      cmp.Or(extra.Recipe, base.Recipe),
		ActiveCount: active,
		DoneCount:   done,
		FailedCount: failed,
		Nodes:       nodes,
		Edges:       edges,
	}
	merged.D2Source = RenderTopologyD2(merged)
	return merged
}

func mergeTopologyNodes(base, extra []TopologyNode) []TopologyNode {
	out := make([]TopologyNode, 0, len(base)+len(extra))
	index := make(map[string]int, len(base)+len(extra))
	for _, node := range base {
		index[node.ID] = len(out)
		out = append(out, cloneTopologyNode(node))
	}
	for _, node := range extra {
		if pos, exists := index[node.ID]; exists {
			out[pos] = overlayTopologyNode(out[pos], node)
			continue
		}
		index[node.ID] = len(out)
		out = append(out, cloneTopologyNode(node))
	}
	return out
}

func cloneTopologyNode(node TopologyNode) TopologyNode {
	node.Needs = slices.Clone(node.Needs)
	node.Writes = slices.Clone(node.Writes)
	return node
}

func overlayTopologyNode(base, extra TopologyNode) TopologyNode {
	merged := cloneTopologyNode(base)
	merged.Label = cmp.Or(extra.Label, merged.Label)
	merged.Role = cmp.Or(extra.Role, merged.Role)
	merged.Model = cmp.Or(extra.Model, merged.Model)
	merged.State = cmp.Or(extra.State, merged.State)
	merged.Summary = cmp.Or(extra.Summary, merged.Summary)
	if len(extra.Needs) > 0 {
		merged.Needs = slices.Clone(extra.Needs)
	}
	if len(extra.Writes) > 0 {
		merged.Writes = slices.Clone(extra.Writes)
	}
	if extra.DurationMs > 0 {
		merged.DurationMs = extra.DurationMs
	}
	return merged
}

func mergeTopologyEdges(base, extra []TopologyEdge) []TopologyEdge {
	out := make([]TopologyEdge, 0, len(base)+len(extra))
	seen := make(map[TopologyEdge]bool, len(base)+len(extra))
	for _, edge := range base {
		if !seen[edge] {
			seen[edge] = true
			out = append(out, edge)
		}
	}
	for _, edge := range extra {
		if !seen[edge] {
			seen[edge] = true
			out = append(out, edge)
		}
	}
	return out
}

var d2Escapes = map[rune]string{
	'"':  `\"`,
	'\\': `\\`,
	'\n': `\n`,
	'\r': `\r`,
	'\t': `\t`,
	'\a': `\a`,
	'\b': `\b`,
	'\f': `\f`,
	'\v': `\v`,
}

func RenderTopologyD2(snap TopologySnapshot) string {
	var out strings.Builder
	out.WriteString("direction: right\n")
	for _, node := range snap.Nodes {
		label := fmt.Sprintf("%s (%s) [%s]", cmp.Or(node.Label, node.ID), cmp.Or(node.Role, "worker"), cmp.Or(node.State, "pending"))
		fmt.Fprintf(&out, "%s: %s\n", quoteD2String(node.ID, true), quoteD2String(label, false))
	}
	sortedEdges := slices.Clone(snap.Edges)
	slices.SortFunc(sortedEdges, func(a, b TopologyEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
	})
	for _, edge := range sortedEdges {
		if edge.From == "" || edge.To == "" {
			continue
		}
		if edge.Kind != "" {
			fmt.Fprintf(&out, "%s -> %s: %s\n", quoteD2String(edge.From, true), quoteD2String(edge.To, true), quoteD2String(edge.Kind, false))
			continue
		}
		fmt.Fprintf(&out, "%s -> %s\n", quoteD2String(edge.From, true), quoteD2String(edge.To, true))
	}
	return out.String()
}

func quoteD2String(s string, inKey bool) string {
	var out strings.Builder
	out.Grow(len(s) + 2)
	out.WriteByte('"')
	for _, r := range s {
		writeD2Rune(&out, r, inKey)
	}
	out.WriteByte('"')
	return out.String()
}

func writeD2Rune(out *strings.Builder, r rune, inKey bool) {
	if esc, ok := d2Escapes[r]; ok {
		out.WriteString(esc)
		return
	}
	if !inKey && r == '$' {
		out.WriteString(`\$`)
		return
	}
	if r < 0x20 || r == 0x7f {
		out.WriteByte(' ')
		return
	}
	out.WriteRune(r)
}
