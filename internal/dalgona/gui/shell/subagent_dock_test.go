//go:build gui

package shell

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func childSnap(parentKey, childKey state.ThreadKey, childStatus rpc.ThreadStatus) *state.View {
	parent := openThread(parentKey, "Parent")
	parent.Children = []state.Child{{Thread: childKey}}
	child := openThread(childKey, "Worker 1")
	child.Thread.Status = childStatus
	snap := connectedView(summary(parentKey.Thread, "Parent", ""))
	snap.Threads = []*state.ThreadView{parent, child}
	return snap.View()
}

func TestSubagentDockCoalescesAt150msPromotesWaitingAndIdlesAtZeroFPS(t *testing.T) {
	h := newHarness(t)
	h.moving = false
	parentKey := state.ThreadKey{Endpoint: local, Thread: "parent-1"}
	childKey := state.ThreadKey{Endpoint: local, Thread: "worker-1"}
	v1 := childSnap(parentKey, childKey, rpc.ThreadStatus{Type: "active"})
	h.shell.Adopt(parentKey)
	h.settle(v1)
	if !h.has("Subagents · 1 working") || !h.has("Worker 1 · Working") {
		t.Fatalf("initial subagent dock missing labels: %v", h.labels())
	}
	assertQuiescentFrames(t, h, v1, "settled working subagent dock")

	vDone := childSnap(parentKey, childKey, rpc.ThreadStatus{Type: "idle"})
	h.now = h.now.Add(40 * time.Millisecond)
	h.frame(vDone)
	if !h.has("Subagents · 1 working") {
		t.Fatalf("non-urgent update bypassed 150ms coalescer: %v", h.labels())
	}
	if !h.woke {
		t.Fatal("expected one-shot coalescer wakeup during 150ms window")
	}

	h.moving = true
	h.now = h.now.Add(subagentCoalesce)
	h.frame(vDone)
	if !h.has("Subagents · 1 done") {
		t.Fatalf("coalesced update did not flush after 150ms: %v", h.labels())
	}
	assertQuiescentFrames(t, h, vDone, "post-coalesce subagent dock")
	checkSubagentWaitPromotion(t, h, parentKey, childKey)
}

func checkSubagentWaitPromotion(t *testing.T, h *harness, parentKey, childKey state.ThreadKey) {
	t.Helper()
	vWait := childSnap(parentKey, childKey, rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}})
	h.now = h.now.Add(20 * time.Millisecond)
	h.frame(vWait)
	if !h.has("Subagents · 1 waiting") || !h.has("Worker 1 · Waiting") {
		t.Fatalf("Waiting subagent did not promote immediately: %v", h.labels())
	}
	assertQuiescentFrames(t, h, vWait, "waiting subagent dock")

	h.click(vWait, "Agents")
	if got := h.panels[agentsRoute].opened; len(got) != 1 || got[0].Thread != parentKey {
		t.Fatalf("Agents button opened %+v, want agents route for %v", got, parentKey)
	}
}
