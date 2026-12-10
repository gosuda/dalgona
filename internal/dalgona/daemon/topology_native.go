package daemon

import (
	"context"
	"slices"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type topologyTracker struct {
	mu        sync.RWMutex
	snapshots map[string]orchestrate.TopologySnapshot
}

func newTopologyTracker() *topologyTracker {
	return &topologyTracker{snapshots: map[string]orchestrate.TopologySnapshot{}}
}

func (t *topologyTracker) record(threadID string, snap orchestrate.TopologySnapshot) {
	if threadID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.snapshots[threadID] = cloneOrchestrateTopology(snap)
}

func (t *topologyTracker) clear(threadID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.snapshots, threadID)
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
