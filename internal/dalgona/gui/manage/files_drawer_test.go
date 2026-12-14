//go:build gui

package manage

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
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
	r.click(p, "Keep editing")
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

func renderShellDocked(r *rig, s *shell.Shell, v *state.View) {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1280, 900)),
		Source:      r.router.Source(),
	}
	s.Layout(gtx, shell.Frame{Theme: theme.Night, View: v, Still: true})
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(nil)
}

func newDockedDrawerShell(r *rig) *shell.Shell {
	return shell.New(shell.Config{
		Shaper: r.shaper,
		Window: "window-1",
		Submit: r.owner.Submit,
		Parts: shell.Parts{
			Panels: map[string]shell.Panel{
				"files":    r.panels.Files,
				"terminal": r.panels.Terminal,
			},
		},
	})
}

func TestDockedDrawerCleanFilesRebindsAndReleasesLeaseOnThreadSwitch(t *testing.T) {
	r, p, _ := filesRig(t)
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.open(localThread)
	s := newDockedDrawerShell(r)
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	renderShellDocked(r, s, r.owner.View())
	if p.phase != grantOpen {
		t.Fatalf("Files phase before switch = %v, want grantOpen", p.phase)
	}

	s.Show(localThread)
	renderShellDocked(r, s, r.owner.View())
	if p.target != localThread {
		t.Fatalf("Files target after thread switch = %v, want %v", p.target, localThread)
	}
	assertFilesLeaseReleased(t, r, p)
}

func TestDockedDrawerDirtyFilesPromptsGuardOnThreadSwitch(t *testing.T) {
	r, p, _ := filesRig(t)
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.open(localThread)
	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")

	s := newDockedDrawerShell(r)
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	renderShellDocked(r, s, r.owner.View())

	s.Show(localThread)
	renderShellDocked(r, s, r.owner.View())
	r.mustShow("has unsaved changes")
	if p.target != remoteThread || p.doc.text.text() != "unsaved edits" {
		t.Fatalf("dirty switch lost buffer or target: target=%v text=%q", p.target, p.doc.text.text())
	}
	if len(r.daemon.sent(rpc.MethodWorkspaceClose)) != 0 {
		t.Fatal("dirty switch closed workspace before Discard/Save")
	}

	clickShellDocked(r, s, r.owner.View(), "Discard changes")
	renderShellDocked(r, s, r.owner.View())
	if p.target != localThread {
		t.Fatalf("Files target after Discard = %v, want %v", p.target, localThread)
	}
	assertFilesLeaseReleased(t, r, p)
}

func clickShellDocked(r *rig, s *shell.Shell, v *state.View, label string) {
	r.t.Helper()
	for _, n := range r.nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Label == label {
			b := n.Desc.Bounds
			at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
			r.router.Queue(
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			)
			renderShellDocked(r, s, v)
			return
		}
	}
	r.t.Fatalf("no button %q in docked shell frame", label)
}

func TestDockedDrawerTerminalRebindsIdleAndProtectsLiveSessionOnSwitch(t *testing.T) {
	t.Run("idleTerminal", func(t *testing.T) {
		r, p, _ := terminalRig(t)
		r.daemon.thread(localThread, "Local name", "", "/work/local")
		r.open(localThread)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("terminal")
		renderShellDocked(r, s, r.owner.View())
		if p.phase != grantOpen {
			t.Fatalf("idle Terminal phase before switch = %v, want grantOpen", p.phase)
		}

		s.Show(localThread)
		renderShellDocked(r, s, r.owner.View())
		if p.target != localThread || p.phase != grantClosed {
			t.Fatalf("idle Terminal after switch = (target=%v, phase=%v), want (%v, grantClosed)", p.target, p.phase, localThread)
		}
		eventually(t, "idle Terminal workspace closed on switch", func() bool {
			return len(r.daemon.sent(rpc.MethodWorkspaceClose)) >= 1
		})
	})

	t.Run("attachedTerminal", func(t *testing.T) {
		r, p, _ := terminalRig(t)
		r.daemon.thread(localThread, "Local name", "", "/work/local")
		r.open(localThread)
		r.startTerminal(p)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("terminal")
		renderShellDocked(r, s, r.owner.View())

		s.Show(localThread)
		renderShellDocked(r, s, r.owner.View())
		if !p.ActiveSession() || p.target != remoteThread {
			t.Fatalf("attached Terminal broken on switch: active=%v target=%v", p.ActiveSession(), p.target)
		}
		if len(r.daemon.sent(rpc.MethodTerminalDetach)) != 0 {
			t.Fatal("thread switch detached live Terminal session")
		}
		r.mustShow("is still attached; detach it before switching threads.")
	})
}

func TestDockedDrawerClearMissingClosesCleanFilesAndGuardsDirtyFiles(t *testing.T) {
	t.Run("cleanFiles", func(t *testing.T) {
		r, p, _ := filesRig(t)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("files")
		renderShellDocked(r, s, r.owner.View())

		missingSnap := state.Snapshot{
			Endpoints: []state.EndpointView{{ID: remoteEndpoint, Label: "builder", Kind: client.EndpointDaemon, Phase: client.PhaseConnected, Live: true}},
			Threads:   []*state.ThreadView{{Key: remoteThread, Missing: true, Thread: rpc.Thread{ID: remoteThread.Thread, Name: "Remote name"}}},
		}
		renderShellDocked(r, s, missingSnap.View())
		if s.DrawerOpen() {
			t.Fatal("clearMissing left clean docked Files drawer open")
		}
		assertFilesLeaseReleased(t, r, p)
	})

	t.Run("dirtyFiles", func(t *testing.T) {
		r, p, _ := filesRig(t)
		renderDocked(r, p)
		r.click(p, "File a.txt")
		r.settle(p, &p.work)
		r.typeInto(p, "File text", "unsaved edits")

		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("files")
		renderShellDocked(r, s, r.owner.View())

		missingSnap := state.Snapshot{
			Endpoints: []state.EndpointView{{ID: remoteEndpoint, Label: "builder", Kind: client.EndpointDaemon, Phase: client.PhaseConnected, Live: true}},
			Threads:   []*state.ThreadView{{Key: remoteThread, Missing: true, Thread: rpc.Thread{ID: remoteThread.Thread, Name: "Remote name"}}},
		}
		renderShellDocked(r, s, missingSnap.View())
		renderShellDocked(r, s, missingSnap.View())
		if !s.DrawerOpen() {
			t.Fatal("clearMissing closed dirty docked Files drawer")
		}
		r.mustShow("has unsaved changes")
		if p.doc.text.text() != "unsaved edits" {
			t.Fatalf("clearMissing lost unsaved buffer: %q", p.doc.text.text())
		}
	})
}

func TestFilesCloseReleasesWorkspaceAndStopsWatch(t *testing.T) {
	r, p, _ := filesRig(t)
	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")
	if p.phase != grantOpen || p.watch == "" {
		t.Fatalf("Files state before Close = (phase=%v, watch=%q), want open and watching", p.phase, p.watch)
	}

	p.Close()
	assertFilesLeaseReleased(t, r, p)
	if p.doc.dirty() || p.routePath != "" || p.moving != moveNone {
		t.Fatalf("Files state after Close not reset: dirty=%v routePath=%q moving=%v", p.doc.dirty(), p.routePath, p.moving)
	}
	p.Close()
	if got := len(r.daemon.sent(rpc.MethodWorkspaceClose)); got != 1 {
		t.Fatalf("second Close sent %d workspace closes, want 1", got)
	}
}
