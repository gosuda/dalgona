//go:build gui

package shell

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func assertQuiescentFrames(t *testing.T, h *harness, v *state.View, label string) {
	t.Helper()
	for i := range 4 {
		h.frame(v)
		if h.woke {
			t.Fatalf("%s frame %d requested unexpected wakeup at %v (now=%v)", label, i, h.wake, h.now)
		}
	}
}

func TestSidebarCollapseAnimatesThenSettlesToZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.moving = true
	var savedW int
	var savedCollapsed bool
	h.shell.sidebar.onChange = func(w int, c bool) {
		savedW, savedCollapsed = w, c
	}
	v := connectedView(manyRows(2)...).View()
	h.settle(v)
	if w, collapsed := h.shell.SidebarState(); w != int(sidebarDefaultWidth) || collapsed {
		t.Fatalf("initial sidebar = (%d, %v), want (%d, false)", w, collapsed, int(sidebarDefaultWidth))
	}
	h.press(v, "B", key.ModShortcut)
	if !savedCollapsed || savedW != int(sidebarDefaultWidth) || !h.woke {
		t.Fatalf("collapse state = (%d, %v, woke=%v), want (%d, true, true)", savedW, savedCollapsed, h.woke, int(sidebarDefaultWidth))
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "collapsed sidebar")
	if _, ok := h.button(sidebarToggleLabel); !ok {
		t.Fatalf("collapsed wide shell lacks %q toggle: %v", sidebarToggleLabel, h.labels())
	}
	h.press(v, "B", key.ModShortcut)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if nav := h.region(navigationLabel); nav.Dx() != int(sidebarDefaultWidth) {
		t.Fatalf("expanded sidebar width = %d, want %d", nav.Dx(), int(sidebarDefaultWidth))
	}
}

func TestSidebarResizeEdgeClampsWidthAndPersists(t *testing.T) {
	h := newHarness(t)
	var persisted int
	h.shell.sidebar.onChange = func(w int, _ bool) { persisted = w }
	v := connectedView(manyRows(2)...).View()
	h.settle(v)
	edgeX := float32(sidebarDefaultWidth)
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX+250, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX+250, 200)})
	h.frame(v)
	if w, _ := h.shell.SidebarState(); w != int(theme.RailMax) || persisted != int(theme.RailMax) {
		t.Fatalf("oversized drag = (%d, persisted %d), want %d", w, persisted, int(theme.RailMax))
	}
	edgeX = float32(theme.RailMax)
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX-400, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX-400, 200)})
	h.frame(v)
	if w, _ := h.shell.SidebarState(); w != int(theme.RailMin) || persisted != int(theme.RailMin) {
		t.Fatalf("undersized drag = (%d, persisted %d), want %d", w, persisted, int(theme.RailMin))
	}
}

func TestSidebarPinnedHeaderStaysVisibleWhileThreadListScrolls(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 480)
	v := connectedView(manyRows(25)...).View()
	h.settle(v)
	before, ok := h.button(startLabel)
	if !ok {
		t.Fatal("missing pinned Start thread button")
	}
	h.shell.nav.list.ScrollTo(15)
	h.settle(v)
	after, ok := h.button(startLabel)
	if !ok || after.Desc.Bounds != before.Desc.Bounds {
		t.Fatalf("pinned Start thread moved from %v to %v (present=%v)", before.Desc.Bounds, after.Desc.Bounds, ok)
	}
}

func waitingFilterSnapshot() state.Snapshot {
	plain := summary("t-plain", "Refactor parser", "")
	plain.Cwd = "/work/alpha"
	waiting := summary("t-wait", "Deploy server", "")
	waiting.Cwd = "/work/beta"
	waiting.Status = state.ThreadStatus{Type: "active", Wait: state.ApprovalWait}
	root := summary("t-root", "Coordinate tasks", "")
	root.Cwd = "/work/alpha"
	rootKey := state.ThreadKey{Endpoint: local, Thread: "t-root"}
	childKey := state.ThreadKey{Endpoint: local, Thread: "t-child"}
	rootTV := openThread(rootKey, "Coordinate tasks")
	rootTV.Thread.Cwd = "/work/alpha"
	rootTV.Children = []state.Child{{Thread: childKey, Cwd: "/work/alpha"}}
	childTV := openThread(childKey, "Worker agent")
	childTV.Requests = []state.RequestView{{Key: state.RequestKey{Thread: childKey, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true}}
	snap := connectedView(plain, waiting, root)
	snap.Threads = []*state.ThreadView{rootTV, childTV}
	return snap
}

func assertButtons(t *testing.T, h *harness, present bool, names ...string) {
	t.Helper()
	for _, name := range names {
		_, ok := h.button(name)
		if ok != present {
			t.Errorf("button %q present=%v, want %v", name, ok, present)
		}
	}
}

func TestSidebarFilterNeverHidesWaitingOrSubagentWaitingThreads(t *testing.T) {
	h := newHarness(t)
	v := waitingFilterSnapshot().View()
	h.settle(v)
	for _, want := range []string{"alpha", "beta", "Subagent waiting · needs approval"} {
		if !h.has(want) {
			t.Errorf("sidebar missing %q in %v", want, h.labels())
		}
	}
	if err := h.shell.sidebar.ensureFilter().SetDraft(textinput.Draft{Text: "zzzz-no-match"}); err != nil {
		t.Fatal(err)
	}
	h.settle(v)
	assertButtons(t, h, false, "Refactor parser")
	assertButtons(t, h, true, "Deploy server", "Coordinate tasks")
	if err := h.shell.sidebar.ensureFilter().SetDraft(textinput.Draft{}); err != nil {
		t.Fatal(err)
	}
	h.click(v, waitingFilterLabel)
	h.settle(v)
	assertButtons(t, h, false, "Refactor parser")
	assertButtons(t, h, true, "Deploy server", "Coordinate tasks")
}

func TestWaitingFilterUsesTheReloadedLaneWhileTheThreadReconnects(t *testing.T) {
	h := newHarness(t)
	fresh := summary("compile", "Current build", "")
	fresh.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	s := connectedView(fresh)
	s.Endpoints[0].Link.Generation++
	key := state.ThreadKey{Endpoint: local, Thread: fresh.ID}
	stale := openThread(key, "Previous build", state.TurnView{ID: "old", Status: "completed"})
	stale.Thread.Status = state.ThreadStatus{Type: "idle"}
	s.Threads = []*state.ThreadView{stale}
	v := s.View()
	h.settle(v)
	h.click(v, waitingFilterLabel)
	h.settle(v)
	assertButtons(t, h, true, "Current build")
	assertButtons(t, h, false, "Previous build")
	assertButtonDescription(t, h, "Current build", "needs an answer")
	pressNextFamily(t, h, v, key, "Current build")
}

func TestShortcutShiftAJumpsBetweenWaitingThreads(t *testing.T) {
	h := newHarness(t)
	first := summary("t-1", "First wait", "")
	first.Status = state.ThreadStatus{Type: "active", Wait: state.ApprovalWait}
	second := summary("t-2", "Second wait", "")
	second.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	idle := summary("t-3", "Idle thread", "")
	snap := connectedView(idle, first, second)
	snap.Threads = []*state.ThreadView{
		openThread(state.ThreadKey{Endpoint: local, Thread: "t-1"}, "First wait"),
		openThread(state.ThreadKey{Endpoint: local, Thread: "t-2"}, "Second wait"),
	}
	v := snap.View()
	h.settle(v)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if h.shell.Open().Thread != "t-1" {
		t.Fatalf("first Cmd+Shift+A opened %v, want t-1", h.shell.Open())
	}
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if h.shell.Open().Thread != "t-2" {
		t.Fatalf("second Cmd+Shift+A opened %v, want t-2", h.shell.Open())
	}
}

func TestNarrowDrawerDismissesOnScrimAndEscapeWithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(640, 820)
	h.moving = true
	v := twoLanes(loaded(manyRows(2)...), loaded(summary("r1", "Remote", "")), client.PhaseConnected).View()
	h.settle(v)
	h.click(v, sidebarToggleLabel)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if !h.shell.sidebar.drawerOpen {
		t.Fatal("narrow drawer did not open")
	}
	for i := range 3 {
		h.frame(v)
		if h.woke {
			t.Fatalf("settled open drawer frame %d requested wakeup", i)
		}
	}
	h.press(v, key.NameEscape, 0)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if h.shell.sidebar.drawerOpen {
		t.Fatal("Escape did not close narrow drawer")
	}
	h.press(v, "B", key.ModShortcut)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	h.clickAt(image.Rect(580, 200, 620, 240))
	h.frame(v)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if h.shell.sidebar.drawerOpen {
		t.Fatal("scrim click did not close narrow drawer")
	}
	for i := range 3 {
		h.frame(v)
		if h.woke {
			t.Fatalf("settled closed drawer frame %d requested wakeup", i)
		}
	}
}
