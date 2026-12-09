//go:build gui

package manage

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func renderDocked(r *rig, p shell.Panel) layout.Context {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(440, 900)),
		Source:      r.router.Source(),
	}
	env := r.env()
	env.Docked = true
	env.Modal = false
	p.Layout(gtx, env)
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(nil)
	return gtx
}

func assertDirtyFilesTabGuard(t *testing.T, r *rig, p *Files, nextTab shell.Route, points *int) {
	t.Helper()
	if !p.RequestLeave(nextTab) {
		t.Fatal("dirty Files.RequestLeave(changes) returned false")
	}
	renderDocked(r, p)
	r.mustShow("has unsaved changes")
	if *points != 0 {
		t.Fatalf("docked Files painted %d pointed buttons, want 0 (V03)", *points)
	}
	r.click(p, "Cancel")
	renderDocked(r, p)
	if p.doc.text.text() != "unsaved edits" || len(r.opened) != 0 {
		t.Fatalf("Cancel lost edits or navigated: text=%q opened=%+v", p.doc.text.text(), r.opened)
	}
	if !p.RequestLeave(nextTab) {
		t.Fatal("second dirty RequestLeave returned false")
	}
	renderDocked(r, p)
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if len(r.opened) != 1 || r.opened[0] != nextTab {
		t.Fatalf("Discard changes opened %+v, want %+v", r.opened, nextTab)
	}
}

func assertDockedFilesIdle(t *testing.T, r *rig, p *Files) {
	t.Helper()
	_, _ = r.router.WakeupTime()
	for i := range 4 {
		renderDocked(r, p)
		if wake, woke := r.router.WakeupTime(); woke {
			t.Fatalf("docked Files idle frame %d requested wakeup at %v", i, wake)
		}
	}
}

func assertFilesLeaseReleased(t *testing.T, r *rig, p *Files) {
	t.Helper()
	if p.phase != grantClosed {
		t.Fatalf("Files phase after leave = %v, want grantClosed", p.phase)
	}
	if p.watch != "" {
		t.Fatalf("Files watch after leave = %q, want empty", p.watch)
	}
	eventually(t, "workspace close and unwatch sent on leave", func() bool {
		return len(r.daemon.sent(rpc.MethodWorkspaceClose)) >= 1 && len(r.daemon.sent(rpc.MethodWorkspaceUnwatch)) >= 1
	})
}

func TestFilesDockedGuardTextInputZeroPointsAndZeroIdleFrames(t *testing.T) {
	r, p, _ := filesRig(t)

	points := 0
	prevHook := pointShown
	pointShown = func(layout.Context, action) { points++ }
	defer func() { pointShown = prevHook }()

	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")

	points = 0
	gtx := renderDocked(r, p)
	if !p.TextInputFocused(gtx) {
		t.Fatal("Files.TextInputFocused returned false while File text editor held focus")
	}
	assertDirtyFilesTabGuard(t, r, p, shell.Route{Panel: "changes", Thread: remoteThread}, &points)
	assertFilesLeaseReleased(t, r, p)
	assertDockedFilesIdle(t, r, p)
}

func TestFilesDockedCleanLeaveReleasesWorkspaceAndWatch(t *testing.T) {
	r, p, _ := filesRig(t)
	renderDocked(r, p)
	if p.phase != grantOpen {
		t.Fatalf("initial Files phase = %v, want grantOpen", p.phase)
	}
	if p.RequestLeave(shell.Route{Panel: "changes", Thread: remoteThread}) {
		t.Fatal("clean Files.RequestLeave(changes) unexpectedly blocked leave")
	}
	assertFilesLeaseReleased(t, r, p)
}

func TestFilesDockedRequestLeaveGuardsClose(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "changed")

	if !p.RequestLeave(shell.Route{}) {
		t.Fatal("dirty Files.RequestLeave(close) returned false")
	}
	renderDocked(r, p)
	r.mustShow("has unsaved changes")
	if r.closed != 0 {
		t.Fatalf("dirty close closed immediately (%d)", r.closed)
	}
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if r.closed != 1 {
		t.Fatalf("Discard changes closed %d times, want 1", r.closed)
	}
	r.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderDocked(r, p)
}
