//go:build gui

package decision

import (
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDockAnswersMirroredChildOnceOnCurrentLink(t *testing.T) {
	child := request("run-checks", methodCommand, 11, `{"threadId":"worker","turnId":"u2","itemId":"c1","startedAtMs":1,"command":"make check","cwd":"/work"}`)
	child.Key.Thread.Thread = "worker"
	later := request("run-docs", methodCommand, 18, `{"threadId":"docs","turnId":"u3","itemId":"c2","startedAtMs":1,"command":"make docs","cwd":"/work"}`)
	later.Key.Thread.Thread = "docs"
	root := thread(child)
	root.Link.Generation++
	root.Children = []state.Child{{Thread: later.Key.Thread}, {Thread: child.Key.Thread}}
	direct, sibling := thread(child), thread(later)
	direct.Key, direct.Link = child.Key.Thread, root.Link
	sibling.Key, sibling.Link = later.Key.Thread, root.Link

	stale := request(child.Key.Request, methodCommand, 2, `{"threadId":"worker","turnId":"u1","itemId":"old","startedAtMs":1,"command":"make clean","cwd":"/work"}`)
	stale.Key.Thread = child.Key.Thread
	stale.Answered, stale.Actionable = true, false
	retired := request("old-only", methodCommand, 3, `{"threadId":"worker","turnId":"u1","itemId":"other","startedAtMs":1,"command":"make all","cwd":"/work"}`)
	retired.Key.Thread = child.Key.Thread
	previous := thread(stale, retired)
	previous.Key = child.Key.Thread

	h := newHarness(t)
	h.ax = accesstest.New()
	before := sceneWith(root, sibling, previous)
	mirrored := sceneWith(root, sibling, direct)
	for _, sc := range []scene{before, mirrored} {
		requireChildQueue(t, sc, root.Link, &child, &later)
		h.frame(sc)
		requireSingleChildCard(t, h)
	}
	if len(h.submitted) != 0 {
		t.Fatalf("presenting the child submitted %v before activation", h.submitted)
	}
	h.click("Accept", semantic.Button)
	h.frame(mirrored)
	h.frame(mirrored)
	got := h.onlyAnswer()
	if got.Link != root.Link || got.Arrival != child.Arrival {
		t.Fatalf("answered on %v at %d, want %v at %d", got.Link, got.Arrival, root.Link, child.Arrival)
	}
	if got.Request != child.Key || decisionOf(t, got.Result) != "accept" {
		t.Fatalf("answered %v with %s, want accept for %v", got.Request, got.Result, child.Key)
	}
}

func TestSentHeadDisablesTheSiblingWindowUntilResolution(t *testing.T) {
	sent := request("posted", methodCommand, 2, commandParams)
	sent.Answered, sent.Actionable = true, false
	parent := thread(sent)
	later := request("later", methodCommand, 3, commandParams)
	later.Key.Thread.Thread = "build"
	child := thread(later)
	child.Key = later.Key.Thread
	child.Thread = state.ThreadSummary{ID: child.Key.Thread, ParentThreadID: parent.Key.Thread}
	h := newHarness(t)
	held := sceneWith(child, parent)
	h.frame(held)
	if !h.must("Accept", semantic.Button).Desc.Disabled {
		t.Fatal("a second window could accept a later request while the first reply was still pending")
	}
	if len(h.submitted) != 0 {
		t.Fatalf("opening a later card sent %v", h.submitted)
	}
	next := sceneWith(child, thread())
	h.frame(next)
	if h.must("Accept", semantic.Button).Desc.Disabled {
		t.Fatal("a blocked snapshot changed the original sender after the other request resolved")
	}
	h.click("Accept", semantic.Button)
	h.frame(next)
	if got := h.onlyAnswer(); got.Request != later.Key || decisionOf(t, got.Result) != "accept" {
		t.Fatalf("released window submitted %+v, want the child's own acceptance", got)
	}
}

func requireChildQueue(t *testing.T, sc scene, link client.Link, child, sibling *state.RequestView) {
	t.Helper()
	if len(sc.queue) != 2 {
		t.Fatalf("got %d pending commands, want one per current child", len(sc.queue))
	}
	for i, want := range [...]*state.RequestView{child, sibling} {
		got := &sc.queue[i]
		if got.view.Key != want.Key || got.link != link || got.view.Arrival != want.Arrival {
			t.Fatalf("command %d is %v on %v at %d, want %v on %v at %d", i, got.view.Key, got.link, got.view.Arrival, want.Key, link, want.Arrival)
		}
	}
}

func requireSingleChildCard(t *testing.T, h *harness) {
	t.Helper()
	dialogs := 0
	for _, n := range h.ax.Nodes {
		if n.Role == platform.RoleDialog && !n.Bounds.Empty() {
			dialogs++
		}
	}
	if dialogs != 1 || !h.showsExactly("make check") || !h.shows("1 of 2") {
		t.Fatalf("want one visible card for the oldest child command; got %d dialogs, labels %q", dialogs, h.labels())
	}
}
