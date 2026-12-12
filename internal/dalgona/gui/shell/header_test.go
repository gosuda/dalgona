//go:build gui

package shell

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestHeaderInlineClickToRenameSubmitsNameSetAndTransientNotice(t *testing.T) {
	h := newHarness(t)
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	tv := openThread(key1, "Initial Title")
	tv.Phase = client.PhaseConnected
	tv.Thread.Cwd = "/work/dalgona"
	snap := connectedView(summary("t1", "Initial Title", ""))
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.shell.Adopt(key1)
	h.settle(v)

	h.clickAt(findHeaderTitleBounds(t, h, "Initial Title"))
	h.frame(v)
	h.frame(v)
	if !h.shell.renaming {
		t.Fatal("clicking the thread title did not start inline rename")
	}
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 0, End: 13}, Text: "Refactored Shell"},
		key.SelectionEvent{Start: 16, End: 16},
	)
	h.frame(v)
	h.press(v, key.NameReturn, 0)
	if h.shell.renaming {
		t.Fatal("Enter did not finish inline rename")
	}
	assertRenameSubmitted(t, h.intents, key1, "Refactored Shell")
	if !h.has("Renamed thread to Refactored Shell") {
		t.Fatalf("missing transient rename confirmation; labels = %v", h.labels())
	}
}

func findHeaderTitleBounds(t *testing.T, h *harness, label string) image.Rectangle {
	t.Helper()
	for _, n := range h.nodes {
		if n.Desc.Label == label && n.Desc.Bounds.Min.X >= int(sidebarDefaultWidth) {
			return n.Desc.Bounds
		}
	}
	t.Fatalf("missing header title bounds for %q; nodes = %v", label, h.labels())
	return image.Rectangle{}
}

func assertRenameSubmitted(t *testing.T, intents []state.Intent, wantKey state.ThreadKey, wantName string) {
	t.Helper()
	calls := submitted[state.Call](intents)
	var called *state.Call
	for i := range calls {
		if calls[i].Method == "thread/name/set" {
			called = &calls[i]
		}
	}
	refreshes := submitted[state.Refresh](intents)
	if called == nil || len(refreshes) == 0 || refreshes[0].Thread != wantKey {
		t.Fatalf("inline rename intents = %+v, want thread/name/set call and Refresh", intents)
	}
	params, ok := called.Params.(rpc.ThreadNameSetParams)
	if !ok || params.ThreadID != wantKey.Thread || params.Name != wantName {
		t.Fatalf("thread/name/set params = %#v", called.Params)
	}
}

func TestHeaderFolderPopoverShowsFullPathAndCopyAction(t *testing.T) {
	h := newHarness(t)
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	tv := openThread(key1, "Workspace Check")
	tv.Phase = client.PhaseConnected
	tv.Thread.Cwd = "/home/dev/work/dalgona"
	snap := connectedView(summary("t1", "Workspace Check", ""))
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.shell.Adopt(key1)
	h.settle(v)

	h.click(v, "dalgona")
	if !h.shell.band.folderOpen {
		t.Fatal("clicking the folder band item did not open the workspace location popover")
	}
	if !h.has("/home/dev/work/dalgona") || !h.has("Copy path") {
		t.Fatalf("folder popover missing full path or Copy path action; labels = %v", h.labels())
	}
	h.click(v, "Copy path")
	if h.shell.band.folderOpen {
		t.Fatal("clicking Copy path did not close the folder popover")
	}
	if !h.has("Copied folder path") {
		t.Fatalf("missing transient copy confirmation; labels = %v", h.labels())
	}
}

func TestWideDockCentersComposerWithinTranscriptMaxWidth(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1600, 900)
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	tv := openThread(key1, "Centered Lane")
	tv.Phase = client.PhaseConnected
	snap := connectedView(summary("t1", "Centered Lane", ""))
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.shell.Adopt(key1)
	h.settle(v)

	bounds := h.region("fake composer")
	if bounds.Dx() > int(theme.TranscriptMaxWidth) {
		t.Fatalf("composer width = %d, want <= %d", bounds.Dx(), int(theme.TranscriptMaxWidth))
	}
	workspaceLeft := int(sidebarDefaultWidth)
	leftGap := bounds.Min.X - workspaceLeft
	rightGap := h.size.X - bounds.Max.X
	if leftGap <= 0 || rightGap <= 0 || absInt(leftGap-rightGap) > 2 {
		t.Fatalf("composer bounds %v not centered inside workspace [%d, %d]: leftGap=%d rightGap=%d", bounds, workspaceLeft, h.size.X, leftGap, rightGap)
	}
}

func TestTransientNoticeAutoDismissesWithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	tv := openThread(key1, "Quiet Thread")
	tv.Phase = client.PhaseConnected
	snap := connectedView(summary("t1", "Quiet Thread", ""))
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.shell.Adopt(key1)
	h.settle(v)

	h.press(v, "A", key.ModShortcut|key.ModShift)
	if len(h.shell.notices.entries) != 1 || !h.has("No threads are waiting for input.") {
		t.Fatalf("expected transient no-waiting notice; entries=%+v labels=%v", h.shell.notices.entries, h.labels())
	}
	if !h.woke {
		t.Fatal("transient notice must schedule a one-shot auto-dismiss wakeup")
	}
	h.now = h.now.Add(noticeAutoDismiss + 50*time.Millisecond)
	h.frame(v)
	if len(h.shell.notices.entries) != 0 || h.has("Dismiss") {
		t.Fatalf("transient notice did not auto-dismiss after TTL; entries=%+v", h.shell.notices.entries)
	}
	for i := range 4 {
		h.frame(v)
		if h.woke {
			t.Fatalf("post-dismiss frame %d requested unexpected wakeup at %v", i, h.wake)
		}
	}
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestEnvTextInputFocusedAndModalDismissesFolderPopover(t *testing.T) {
	h := newHarness(t)
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	key2 := state.ThreadKey{Endpoint: local, Thread: "t2"}
	tv1 := openThread(key1, "Thread One")
	tv1.Phase, tv1.Thread.Cwd = client.PhaseConnected, "/work/dalgona"
	tv2 := openThread(key2, "Thread Two")
	tv2.Phase, tv2.Thread.Cwd = client.PhaseConnected, "/work/dalgona"
	snap := connectedView(summary("t1", "Thread One", ""), summary("t2", "Thread Two", ""))
	snap.Threads = []*state.ThreadView{tv1, tv2}
	v := snap.View()
	h.shell.Adopt(key1)
	h.settle(v)

	h.focus(v, h.composer.FocusTag())
	if !lastEnv(h.composer).TextInputFocused {
		t.Fatal("expected Env.TextInputFocused=true while composer holds focus")
	}
	h.click(v, "dalgona")
	if !h.shell.band.folderOpen || !lastEnv(h.composer).TextInputFocused {
		t.Fatal("expected folder popover open and TextInputFocused=true while menu is open")
	}
	h.shell.OpenPalette("")
	h.frame(v)
	if h.shell.band.folderOpen {
		t.Fatal("OpenPalette must dismiss folder popover")
	}
	h.shell.closePalette()
	h.frame(v)
	h.click(v, "dalgona")
	h.shell.openPanel(Route{Panel: statusRoute, Thread: key1}, nil)
	h.frame(v)
	if h.shell.band.folderOpen {
		t.Fatal("opening status panel must dismiss folder popover")
	}
	h.shell.closePanel()
	h.frame(v)
	h.click(v, "dalgona")
	h.shell.navigate(key2, false)
	h.frame(v)
	if h.shell.band.folderOpen {
		t.Fatal("navigating to another thread must dismiss folder popover")
	}
}

func lastEnv(p *focusPart) Env {
	return p.envs[len(p.envs)-1]
}

func TestNarrowDockRespectsHeaderHeightAndPruneClearsStaleWorkspaces(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(480, 260)
	h.composer.height = 400
	key1 := state.ThreadKey{Endpoint: local, Thread: "t1"}
	tv := openThread(key1, "Narrow Short Window")
	tv.Phase = client.PhaseConnected
	row1 := summary("t1", "Narrow Short Window", "")
	row1.Cwd = "/work/old"
	snap := connectedView(row1)
	snap.Threads = []*state.ThreadView{tv}
	h.shell.Adopt(key1)
	h.settle(snap.View())

	dockBounds := h.region(dockLabel)
	headerTitle := h.region("Narrow Short Window")
	if dockBounds.Min.Y < headerTitle.Max.Y {
		t.Fatalf("narrow dock (%v) overlapped header (%v)", dockBounds, headerTitle)
	}
	h.size = image.Pt(1280, 800)
	h.settle(snap.View())
	if _, ok := h.shell.nav.wsHovers["/work/old"]; !ok {
		t.Fatal("expected /work/old workspace hover entry before pruning")
	}
	row2 := summary("t2", "Fresh Workspace", "")
	row2.Cwd = "/work/new"
	h.settle(connectedView(row2).View())
	if _, ok := h.shell.nav.wsHovers["/work/old"]; ok {
		t.Fatal("prune did not delete stale /work/old entry from wsHovers")
	}
	if _, ok := h.shell.nav.wsTips["/work/old"]; ok {
		t.Fatal("prune did not delete stale /work/old entry from wsTips")
	}
}

func TestHeaderShowsParentResolvedBackBarForChildThread(t *testing.T) {
	h := newHarness(t)
	parentKey := state.ThreadKey{Endpoint: local, Thread: "parent-9"}
	childKey := state.ThreadKey{Endpoint: local, Thread: "child-9"}
	child := openThread(childKey, "Builder Worker")
	child.Thread.ParentThreadID = parentKey.Thread
	parentRow := summary(parentKey.Thread, "Release Harness", "")
	childRow := summary(childKey.Thread, "Builder Worker", "")
	childRow.ParentThreadID = parentKey.Thread
	snap := connectedView(parentRow, childRow)
	snap.Threads = []*state.ThreadView{child}
	v := snap.View()
	h.shell.Adopt(childKey)
	h.settle(v)

	const wantBack = backPrefix + "Release Harness"
	if !h.has(wantBack) {
		t.Fatalf("missing parent-resolved back bar %q; labels = %v", wantBack, h.labels())
	}
	h.take()
	h.click(v, wantBack)
	if h.shell.Open() != parentKey {
		t.Fatalf("clicking %q opened %v, want %v", wantBack, h.shell.Open(), parentKey)
	}
	if !containsIntent(h.take(), state.OpenView{Window: testWindow, Thread: parentKey}) {
		t.Fatal("clicking parent back bar did not submit OpenView for parent thread")
	}
}
