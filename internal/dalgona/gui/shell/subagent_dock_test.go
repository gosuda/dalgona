//go:build gui

package shell

import (
	"strconv"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func childSnap(parentKey, childKey state.ThreadKey, childStatus state.ThreadStatus) *state.View {
	parent := openThread(parentKey, "Parent")
	parent.Children = []state.Child{{Thread: childKey}}
	child := openThread(childKey, "Worker 1")
	child.Thread.Status = childStatus
	snap := connectedView(summary(parentKey.Thread, "Parent", ""))
	snap.Threads = []*state.ThreadView{parent, child}
	return snap.View()
}

func multiChildSnap(parentKey state.ThreadKey, statuses []state.ThreadStatus) *state.View {
	parent := openThread(parentKey, "Parent")
	threads := []*state.ThreadView{parent}
	for i, st := range statuses {
		key := state.ThreadKey{Endpoint: parentKey.Endpoint, Thread: "worker-" + strconv.Itoa(i+1)}
		parent.Children = append(parent.Children, state.Child{Thread: key})
		child := openThread(key, "Worker "+strconv.Itoa(i+1))
		child.Thread.Status = st
		threads = append(threads, child)
	}
	snap := connectedView(summary(parentKey.Thread, "Parent", ""))
	snap.Threads = threads
	return snap.View()
}

func TestSubagentDockCoalescesAt150msPromotesWaitingAndIdlesAtZeroFPS(t *testing.T) {
	h := newHarness(t)
	h.moving = false
	parentKey := state.ThreadKey{Endpoint: local, Thread: "parent-1"}
	childKey := state.ThreadKey{Endpoint: local, Thread: "worker-1"}
	v1 := childSnap(parentKey, childKey, state.ThreadStatus{Type: "active"})
	h.shell.Adopt(parentKey)
	h.settle(v1)
	if !h.has("Agents · 0 waiting · 1 working") {
		t.Fatalf("initial subagent capsule missing fixed-slot label: %v", h.labels())
	}
	if h.has("Worker 1 · Working") || h.has("Subagents") {
		t.Fatalf("capsule must not render per-child chips or legacy Subagents label: %v", h.labels())
	}
	capsuleBounds := h.region("Agents · 0 waiting · 1 working")
	if capsuleBounds.Dy() < int(theme.ControlHeight) {
		t.Fatalf("capsule height = %d, want >= %d", capsuleBounds.Dy(), int(theme.ControlHeight))
	}
	assertQuiescentFrames(t, h, v1, "settled working subagent capsule")

	vDone := childSnap(parentKey, childKey, state.ThreadStatus{Type: "idle"})
	h.now = h.now.Add(40 * time.Millisecond)
	h.frame(vDone)
	if !h.has("Agents · 0 waiting · 1 working") {
		t.Fatalf("non-urgent update bypassed 150ms coalescer: %v", h.labels())
	}
	if !h.woke {
		t.Fatal("expected one-shot coalescer wakeup during 150ms window")
	}

	h.moving = true
	h.now = h.now.Add(subagentCoalesce)
	h.frame(vDone)
	if !h.has("Agents · 0 waiting · 0 working") {
		t.Fatalf("coalesced update did not flush after 150ms: %v", h.labels())
	}
	assertQuiescentFrames(t, h, vDone, "post-coalesce subagent capsule")
	checkSubagentWaitPromotion(t, h, parentKey, childKey, capsuleBounds.Dy())
}

func checkSubagentWaitPromotion(t *testing.T, h *harness, parentKey, childKey state.ThreadKey, wantHeight int) {
	t.Helper()
	vWait := childSnap(parentKey, childKey, state.ThreadStatus{Type: "active", Wait: state.ApprovalWait})
	h.now = h.now.Add(20 * time.Millisecond)
	h.frame(vWait)
	const wantLabel = "Agents · 1 waiting · 0 working"
	if !h.has(wantLabel) {
		t.Fatalf("Waiting subagent did not promote immediately: %v", h.labels())
	}
	if gotH := h.region(wantLabel).Dy(); gotH != wantHeight {
		t.Fatalf("capsule height shifted from %d to %d", wantHeight, gotH)
	}
	assertQuiescentFrames(t, h, vWait, "waiting subagent capsule")

	h.click(vWait, wantLabel)
	if got := h.panels[agentsRoute].opened; len(got) != 1 || got[0].Thread != parentKey {
		t.Fatalf("Agents capsule opened %+v, want agents route for %v", got, parentKey)
	}
}

func TestSubagentCapsuleFixedHeightAcrossAgentCountsAndFailedStyling(t *testing.T) {
	h := newHarness(t)
	parentKey := state.ThreadKey{Endpoint: local, Thread: "parent-2"}
	vOne := multiChildSnap(parentKey, []state.ThreadStatus{{Type: "active"}})
	h.shell.Adopt(parentKey)
	h.settle(vOne)
	hOne := h.region("Agents · 0 waiting · 1 working").Dy()

	vMany := multiChildSnap(parentKey, []state.ThreadStatus{
		{Type: "active", Wait: state.ApprovalWait},
		{Type: "active"},
		{Type: "active"},
		{Type: "systemError"},
		{Type: "idle"},
	})
	h.now = h.now.Add(subagentCoalesce)
	h.frame(vMany)
	const wantMany = "Agents · 1 waiting · 2 working · 1 failed"
	if !h.has(wantMany) {
		t.Fatalf("multi-agent capsule label missing %q in %v", wantMany, h.labels())
	}
	if hMany := h.region(wantMany).Dy(); hMany != hOne || hMany < int(theme.ControlHeight) {
		t.Fatalf("capsule height changed across agent counts: one=%d many=%d min=%d", hOne, hMany, int(theme.ControlHeight))
	}
	assertCapsulePaletteTokens(t)
}

func assertCapsulePaletteTokens(t *testing.T) {
	t.Helper()
	p := theme.Night.Palette()
	segs := capsuleSegments(p, subagentSnapshot{waiting: 1, working: 2, failed: 1, done: 1})
	if len(segs) != 4 {
		t.Fatalf("capsuleSegments len = %d, want 4", len(segs))
	}
	if segs[1].color != p.Dim || segs[2].color != p.Dim {
		t.Fatalf("non-failed segments must use dim color, got %+v", segs)
	}
	if segs[3].color != p.FailedText || segs[3].weight != theme.WeightStrong {
		t.Fatalf("failed segment = %+v, want bold failed-text", segs[3])
	}
}

func TestSubagentCapsuleCountsOnlyActiveWaitsInListedChildren(t *testing.T) {
	h := newHarness(t)
	key := state.ThreadKey{Endpoint: local, Thread: "parent"}
	parent := openThread(key, "Parent")
	question := summary("question", "Question", "")
	question.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	failed := summary("failed", "Failed", "")
	failed.Status = state.ThreadStatus{Type: "systemError", Wait: state.ApprovalWait}
	parent.Children = []state.Child{
		{Thread: state.ThreadKey{Endpoint: local, Thread: question.ID}},
		{Thread: state.ThreadKey{Endpoint: local, Thread: failed.ID}},
	}
	snap := connectedView(summary(key.Thread, "Parent", ""), question, failed)
	snap.Threads = []*state.ThreadView{parent}
	h.shell.Adopt(key)
	h.settle(snap.View())
	if !h.has("Agents · 1 waiting · 0 working · 1 failed") {
		t.Fatalf("listed child outcomes miscounted: %v", h.labels())
	}
}

func TestSubagentCapsuleReflectsLiveFlatTopologyExcludingRoot(t *testing.T) {
	h := newHarness(t)
	parentKey := state.ThreadKey{Endpoint: local, Thread: "parent-topo"}
	parent := openThread(parentKey, "Parent Topo")
	parent.Children = []state.Child{{Thread: state.ThreadKey{Endpoint: local, Thread: "missing"}}}
	parent.Topology = &rpc.TopologyReadResult{
		Recipe: "boost",
		Nodes: []rpc.TopologyNode{
			{ID: parentKey.Thread, Label: "Root", Role: "root", State: "running"},
			{ID: "plan", Label: "Planner", Role: "slow", State: "done"},
			{ID: "build", Label: "Builder", Role: "default", State: "working"},
			{ID: "review", Label: "Reviewer", Role: "advisor", State: "waiting"},
			{ID: "future", State: "unreported"},
			{ID: "empty"},
		},
	}
	snap := connectedView(summary(parentKey.Thread, "Parent Topo", ""))
	snap.Threads = []*state.ThreadView{parent}
	v := snap.View()
	h.shell.Adopt(parentKey)
	h.settle(v)
	if got := buildSubagentSnapshot(frame{view: v, open: parent}); got.total() != 6 || got.done != 1 {
		t.Fatalf("missing or unknown agents changed the recorded completion count: %+v", got)
	}
	if !h.has("Agents · 1 waiting · 1 working") {
		t.Fatalf("topology capsule missing expected counts: %v", h.labels())
	}
	assertQuiescentFrames(t, h, v, "topology subagent capsule")
}

func TestSubagentCapsuleMergesTopologyWithChildStatus(t *testing.T) {
	h := newHarness(t)
	key := state.ThreadKey{Endpoint: local, Thread: "parent"}
	parent := openThread(key, "Parent")
	worker := openThread(state.ThreadKey{Endpoint: local, Thread: "worker"}, "Worker")
	worker.Thread.Status = state.ThreadStatus{Type: "active"}
	parent.Children = []state.Child{{Thread: worker.Key}}
	failed := summary("failed", "Failed", "")
	failed.Status = state.ThreadStatus{Type: "systemError"}
	parent.Topology = &rpc.TopologyReadResult{Nodes: []rpc.TopologyNode{
		{ID: "worker", State: "unsupported"},
		{ID: "failed"},
		{ID: "dependency", State: " PenDing "},
		{ID: "unknown", State: "future"},
	}}
	snap := connectedView(summary(key.Thread, "Parent", ""), failed)
	snap.Threads = []*state.ThreadView{parent, worker}
	h.shell.Adopt(key)
	h.settle(snap.View())
	if !h.has("Agents · 1 waiting · 1 working · 1 failed") {
		t.Fatalf("dependency or child status miscounted: %v", h.labels())
	}

	parent.Topology.Nodes[0].State = "running"
	parent.Topology.Nodes[1].State = "done"
	worker.Thread.Status.Wait = state.AnswerWait
	h.frame(snap.View())
	if !h.has("Agents · 2 waiting · 0 working · 1 failed") {
		t.Fatalf("running topology masked a new child wait: %v", h.labels())
	}
}

func TestSubagentCapsuleUsesTheChildsRequestAndTurn(t *testing.T) {
	h := newHarness(t)
	key := state.ThreadKey{Endpoint: local, Thread: "parent"}
	parent := openThread(key, "Parent")
	question := openThread(state.ThreadKey{Endpoint: local, Thread: "question"}, "Question")
	question.Thread.Status = state.ThreadStatus{Type: "active"}
	question.Requests = []state.RequestView{{Key: state.RequestKey{Request: "reply"}, Method: "item/tool/requestUserInput", Actionable: true}}
	failed := openThread(state.ThreadKey{Endpoint: local, Thread: "failed"}, "Worker", state.TurnView{ID: "finished", Status: "failed"})
	failed.Thread.Status = state.ThreadStatus{Type: "idle"}
	parent.Children = []state.Child{{Thread: question.Key}, {Thread: failed.Key}}
	parent.Topology = &rpc.TopologyReadResult{Nodes: []rpc.TopologyNode{
		{ID: "question", State: "running"},
		{ID: "failed", State: "done"},
	}}
	snap := connectedView(summary(key.Thread, "Parent", ""))
	snap.Threads = []*state.ThreadView{parent, question, failed}
	h.shell.Adopt(key)
	h.settle(snap.View())
	if !h.has("Agents · 1 waiting · 0 working · 1 failed") {
		t.Fatalf("the topology hid the child's question or failure: %v", h.labels())
	}
	question.Requests[0].Answered = true
	parent.Topology.Nodes[0].State = ""
	h.now = h.now.Add(subagentCoalesce)
	h.frame(snap.View())
	if !h.has("Agents · 0 waiting · 1 working · 1 failed") {
		t.Fatalf("answered child still requests attention: %v", h.labels())
	}
	snap.Endpoints[0].Link.Generation++
	h.now = h.now.Add(subagentCoalesce)
	h.frame(snap.View())
	if !h.has("Agents · 0 waiting · 0 working") || h.has("1 failed") {
		t.Fatalf("old connection supplied new agent counts: %v", h.labels())
	}
}

func TestSubagentCapsuleDoesNotFinishALiveChildFromTopology(t *testing.T) {
	h := newHarness(t)
	parent := openThread(state.ThreadKey{Endpoint: local, Thread: "parent"}, "Parent")
	turn := state.TurnView{ID: "current", Status: "inProgress"}
	listed := openThread(state.ThreadKey{Endpoint: local, Thread: "listed"}, "Listed", turn)
	loaded := openThread(state.ThreadKey{Endpoint: local, Thread: "loaded"}, "Loaded", turn)
	listed.ActiveTurn, loaded.ActiveTurn = turn.ID, turn.ID
	parent.Children = []state.Child{{Thread: listed.Key}}
	parent.Topology = &rpc.TopologyReadResult{Nodes: []rpc.TopologyNode{
		{ID: listed.Key.Thread, State: "done"},
		{ID: loaded.Key.Thread, State: "completed"},
		{ID: "dependency", State: "pending"},
	}}
	snap := connectedView(summary(parent.Key.Thread, "Parent", ""))
	snap.Threads = []*state.ThreadView{parent, listed, loaded}
	h.shell.Adopt(parent.Key)
	h.settle(snap.View())
	if !h.has("Agents · 1 waiting · 2 working") {
		t.Fatalf("topology hid a live child: %v", h.labels())
	}

	listed.ActiveTurn, listed.Turns[0].Status = "", "completed"
	parent.Topology.Nodes[0].State = "running"
	h.now = h.now.Add(subagentCoalesce)
	h.frame(snap.View())
	if !h.has("Agents · 1 waiting · 1 working") {
		t.Fatalf("child completion did not reach the agent count: %v", h.labels())
	}
	parent.Topology.Nodes[0].State = "done"
	snap.Endpoints[0].Link.Generation++
	h.now = h.now.Add(subagentCoalesce)
	h.frame(snap.View())
	if !h.has("Agents · 1 waiting · 0 working") {
		t.Fatalf("an earlier generation kept the child working: %v", h.labels())
	}
}
