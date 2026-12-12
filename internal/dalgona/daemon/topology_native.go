package daemon

import (
	"context"
	"slices"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

const maxTopologySnapshots = 256

type topologySubscriber struct {
	id uint64
	fn func(rpc.TopologyUpdatedNotification)
}

type topologyEntry struct {
	snap orchestrate.TopologySnapshot
	seq  uint64
}

type topologyTracker struct {
	mu          sync.RWMutex
	snapshots   map[string]topologyEntry
	subs        map[string][]topologySubscriber
	nextSubID   uint64
	nextSnapSeq uint64
	maxEntries  int
}

func newTopologyTracker() *topologyTracker {
	return &topologyTracker{
		snapshots:  map[string]topologyEntry{},
		subs:       map[string][]topologySubscriber{},
		maxEntries: maxTopologySnapshots,
	}
}

func (t *topologyTracker) Subscribe(threadID string, fn func(rpc.TopologyUpdatedNotification)) func() {
	if threadID == "" || fn == nil {
		return func() {}
	}
	t.mu.Lock()
	t.nextSubID++
	id := t.nextSubID
	t.subs[threadID] = append(t.subs[threadID], topologySubscriber{id: id, fn: fn})
	t.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.unsubscribe(threadID, id)
		})
	}
}

func (t *topologyTracker) unsubscribe(threadID string, id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := t.subs[threadID]
	for i, sub := range list {
		if sub.id != id {
			continue
		}
		list = slices.Delete(list, i, i+1)
		if len(list) == 0 {
			delete(t.subs, threadID)
		} else {
			t.subs[threadID] = list
		}
		return
	}
}

func (t *topologyTracker) record(threadID string, snap orchestrate.TopologySnapshot) {
	if threadID == "" {
		return
	}
	cloned := cloneOrchestrateTopology(snap)
	t.mu.Lock()
	t.nextSnapSeq++
	t.snapshots[threadID] = topologyEntry{snap: cloned, seq: t.nextSnapSeq}
	t.evictLocked(threadID)
	subs := slices.Clone(t.subs[threadID])
	t.mu.Unlock()
	for _, sub := range subs {
		sub.fn(orchestrateTopologyNotification(threadID, cloned))
	}
}

func (t *topologyTracker) evictLocked(keep string) {
	limit := t.maxEntries
	if limit <= 0 {
		limit = maxTopologySnapshots
	}
	for len(t.snapshots) > limit {
		victim, ok := t.evictionCandidateLocked(keep)
		if !ok {
			return
		}
		delete(t.snapshots, victim)
	}
}

func (t *topologyTracker) evictionCandidateLocked(keep string) (string, bool) {
	var inactiveID, oldestID string
	var inactiveSeq, oldestSeq uint64
	for id, entry := range t.snapshots {
		if id == keep {
			continue
		}
		oldestID, oldestSeq = pickOlder(oldestID, oldestSeq, id, entry.seq)
		if t.isInactiveLocked(id, entry) {
			inactiveID, inactiveSeq = pickOlder(inactiveID, inactiveSeq, id, entry.seq)
		}
	}
	if inactiveID != "" {
		return inactiveID, true
	}
	return oldestID, oldestID != ""
}

func (t *topologyTracker) isInactiveLocked(id string, entry topologyEntry) bool {
	return entry.snap.ActiveCount == 0 && len(t.subs[id]) == 0
}

func pickOlder(bestID string, bestSeq uint64, candID string, candSeq uint64) (string, uint64) {
	if bestID == "" || candSeq < bestSeq {
		return candID, candSeq
	}
	return bestID, bestSeq
}

func (t *topologyTracker) clear(threadID string) {
	if threadID == "" {
		return
	}
	t.mu.Lock()
	delete(t.snapshots, threadID)
	subs := slices.Clone(t.subs[threadID])
	t.mu.Unlock()
	for _, sub := range subs {
		sub.fn(rpc.TopologyUpdatedNotification{ThreadID: threadID})
	}
}

func (t *topologyTracker) lookup(threadID string) (orchestrate.TopologySnapshot, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	entry, ok := t.snapshots[threadID]
	if !ok {
		return orchestrate.TopologySnapshot{}, false
	}
	return cloneOrchestrateTopology(entry.snap), true
}

func (t *topologyTracker) hook(_ context.Context, threadID string) (rpc.TopologyReadResult, bool, error) {
	snap, ok := t.lookup(threadID)
	if !ok {
		return rpc.TopologyReadResult{}, false, nil
	}
	return orchestrateTopologyToRPC(snap), true, nil
}

func cloneOrchestrateTopology(snap orchestrate.TopologySnapshot) orchestrate.TopologySnapshot {
	nodes := make([]orchestrate.TopologyNode, len(snap.Nodes))
	for i, node := range snap.Nodes {
		node.Needs = slices.Clone(node.Needs)
		node.Writes = slices.Clone(node.Writes)
		nodes[i] = node
	}
	snap.Nodes = nodes
	snap.Edges = slices.Clone(snap.Edges)
	return snap
}

func orchestrateTopologyToRPC(snap orchestrate.TopologySnapshot) rpc.TopologyReadResult {
	nodes := make([]rpc.TopologyNode, 0, len(snap.Nodes))
	for _, node := range snap.Nodes {
		nodes = append(nodes, rpc.TopologyNode{
			ID:         node.ID,
			Label:      node.Label,
			Role:       node.Role,
			Model:      node.Model,
			State:      node.State,
			Needs:      slices.Clone(node.Needs),
			Writes:     slices.Clone(node.Writes),
			Summary:    node.Summary,
			DurationMs: node.DurationMs,
		})
	}
	edges := make([]rpc.TopologyEdge, 0, len(snap.Edges))
	for _, edge := range snap.Edges {
		edges = append(edges, rpc.TopologyEdge{From: edge.From, To: edge.To, Kind: edge.Kind})
	}
	return rpc.TopologyReadResult{
		Recipe:      snap.Recipe,
		ActiveCount: snap.ActiveCount,
		DoneCount:   snap.DoneCount,
		FailedCount: snap.FailedCount,
		D2Source:    snap.D2Source,
		Nodes:       nodes,
		Edges:       edges,
	}
}

func orchestrateTopologyNotification(threadID string, snap orchestrate.TopologySnapshot) rpc.TopologyUpdatedNotification {
	res := orchestrateTopologyToRPC(snap)
	return rpc.TopologyUpdatedNotification{
		ThreadID:    threadID,
		Recipe:      res.Recipe,
		ActiveCount: res.ActiveCount,
		DoneCount:   res.DoneCount,
		FailedCount: res.FailedCount,
		D2Source:    res.D2Source,
		Nodes:       res.Nodes,
		Edges:       res.Edges,
	}
}
