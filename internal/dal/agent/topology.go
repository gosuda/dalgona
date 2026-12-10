package agent

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type TopologyNode struct {
	ID         string
	Label      string
	Role       string
	Model      string
	State      string
	Needs      []string
	Writes     []string
	Summary    string
	DurationMs int64
}

type TopologyEdge struct {
	From string
	To   string
	Kind string
}

type TopologySnapshot struct {
	Recipe      string
	ActiveCount int
	DoneCount   int
	FailedCount int
	D2Source    string
	Nodes       []TopologyNode
	Edges       []TopologyEdge
}

func (t *Thread) Topology(ctx context.Context) (TopologySnapshot, error) {
	v, err := t.view(ctx)
	if err != nil {
		return TopologySnapshot{}, err
	}
	path := event.ActivePath(v.records)
	settings := pathSettings(t.created, v.records)
	rootNode := TopologyNode{
		ID:    t.id,
		Label: cmp.Or(v.state.Name, t.id),
		Role:  "root",
		Model: settings.Model,
		State: topologyThreadState(v.state.Status),
	}
	completed := completedCallsByID(path)
	nodes := []TopologyNode{rootNode}
	edges := make([]TopologyEdge, 0)
	seenNodes := map[string]bool{t.id: true}
	var activeCount, doneCount, failedCount int
	for _, item := range path {
		switch value := item.Event.(type) {
		case event.ChildSpawned:
			if seenNodes[value.ChildID] {
				continue
			}
			seenNodes[value.ChildID] = true
			node := t.childTopologyNode(value, completed)
			nodes = append(nodes, node)
			edges = append(edges, TopologyEdge{From: t.id, To: value.ChildID, Kind: "spawn"})
			activeCount, doneCount, failedCount = tallyTopologyState(node.State, activeCount, doneCount, failedCount)
		case event.MailReceived:
			from := value.Message.From.AgentID
			if from != "" && from != t.id {
				edges = append(edges, TopologyEdge{From: from, To: t.id, Kind: "mail"})
			}
		}
	}
	return TopologySnapshot{
		ActiveCount: activeCount,
		DoneCount:   doneCount,
		FailedCount: failedCount,
		D2Source:    renderTopologyD2(nodes, edges),
		Nodes:       nodes,
		Edges:       edges,
	}, nil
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

func (t *Thread) childTopologyNode(spawned event.ChildSpawned, completed map[string]event.ToolCompleted) TopologyNode {
	node := TopologyNode{
		ID:    spawned.ChildID,
		Label: spawned.ChildID,
		Role:  "worker",
		State: "running",
		Needs: []string{t.id},
	}
	if info, ok := t.host.threadMeta(spawned.ChildID); ok {
		node.Label = cmp.Or(info.Name, spawned.ChildID)
		node.Model = info.Model
		if !info.Created.IsZero() && !info.Updated.IsZero() && info.Updated.After(info.Created) {
			node.DurationMs = info.Updated.Sub(info.Created).Milliseconds()
		}
	}
	if done, finished := completed[spawned.CallID]; finished {
		if done.OK {
			node.State = "done"
		} else {
			node.State = "failed"
		}
		node.Summary = singleLinePreview(done.Output, stubFirstLineLimit)
	}
	return node
}

func (h *Host) threadMeta(id string) (ThreadInfo, bool) {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	info, ok := h.sessions[id]
	return info, ok
}

func topologyThreadState(status event.Status) string {
	switch status {
	case event.StatusTurnRunning, event.StatusAwaitingApproval:
		return "running"
	case event.StatusDamaged:
		return "failed"
	case event.StatusIdle:
		return "done"
	default:
		return "done"
	}
}

func tallyTopologyState(state string, active, done, failed int) (int, int, int) {
	switch state {
	case "running":
		return active + 1, done, failed
	case "failed":
		return active, done, failed + 1
	default:
		return active, done + 1, failed
	}
}

func renderTopologyD2(nodes []TopologyNode, edges []TopologyEdge) string {
	var out strings.Builder
	out.WriteString("direction: right\n")
	for _, node := range nodes {
		label := fmt.Sprintf("%s (%s)", node.Label, node.State)
		fmt.Fprintf(&out, "%q: %q\n", node.ID, label)
	}
	sortedEdges := slices.Clone(edges)
	slices.SortFunc(sortedEdges, func(a, b TopologyEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
	})
	for _, edge := range sortedEdges {
		fmt.Fprintf(&out, "%q -> %q: %q\n", edge.From, edge.To, edge.Kind)
	}
	return out.String()
}
