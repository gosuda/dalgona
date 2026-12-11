package daemon

import (
	"context"
	"slices"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type topologySubscriber struct {
	id uint64
	fn func(rpc.TopologyUpdatedNotification)
}

type topologyTracker struct {
	mu        sync.RWMutex
	snapshots map[string]orchestrate.TopologySnapshot
	subs      map[string][]topologySubscriber
	nextSubID uint64
}

func newTopologyTracker() *topologyTracker {
	return &topologyTracker{
		snapshots: map[string]orchestrate.TopologySnapshot{},
		subs:      map[string][]topologySubscriber{},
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
	t.snapshots[threadID] = cloned
	subs := slices.Clone(t.subs[threadID])
	t.mu.Unlock()
	for _, sub := range subs {
		sub.fn(orchestrateTopologyNotification(threadID, cloned))
	}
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
	snap, ok := t.snapshots[threadID]
	if !ok {
		return orchestrate.TopologySnapshot{}, false
	}
	return cloneOrchestrateTopology(snap), true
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
