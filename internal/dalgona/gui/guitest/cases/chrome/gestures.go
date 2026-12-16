//go:build gui

package chrome

import (
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func visibleSidebar(t *testing.T, r *guitest.Rig) {
	t.Helper()
	connected(t, r)
	if _, show := r.Button("Show sidebar"); show {
		require(t, r.Click("Show sidebar"))
		require(t, r.Advance(theme.MotionEnter))
	}
	require(t, r.Wait("Menu", "Hide sidebar"))
}

func menuPressed(t *testing.T, r *guitest.Rig) {
	visibleSidebar(t, r)
	trigger := r.Access.Find(t, "Menu", platform.RoleButton)
	b := trigger.Bounds
	if trigger.Disabled || b.Empty() {
		t.Fatalf("Menu has no enabled pointer target: %+v", trigger)
	}
	center := b.Min.Add(b.Max).Div(2)
	require(t, r.Input(pointer.Event{
		Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary,
		Position: f32.Pt(float32(center.X), float32(center.Y)),
	}))
	_, _ = r.Router.WakeupTime()
	require(t, r.Advance(theme.MotionQuick/2))
	if at, wake := r.Router.WakeupTime(); !wake || at.After(r.Now) {
		t.Fatal("Menu press did not animate while the pointer was down")
	}
	require(t, r.Advance(theme.MotionQuick/2))
	held := r.Access.Find(t, "Menu", platform.RoleButton)
	if held.Bounds != b || !held.Expandable || held.Expanded || r.Shell.Open() != thread {
		t.Fatalf("pointer down changed the Menu target or activated it: %+v, thread %v", held, r.Shell.Open())
	}
}

func sidebarOpening(t *testing.T, r *guitest.Rig) {
	visibleSidebar(t, r)
	full := r.Access.Find(t, "Thread navigation", platform.RoleList).Bounds
	require(t, r.Click("Hide sidebar"))
	require(t, r.Advance(theme.MotionEnter))
	if r.HasLabel("Thread navigation") {
		t.Fatal("sidebar did not close before reopening")
	}
	require(t, r.Click("Show sidebar"))
	require(t, r.Advance(theme.MotionEnter/2))
	shown := r.Access.Find(t, "Thread navigation", platform.RoleList).Bounds
	if shown.Empty() || !shown.In(full) || shown.Dx() >= full.Dx() || r.Shell.Open() != thread {
		t.Fatalf("halfway through opening, got sidebar %v, fully open %v, thread %v", shown, full, r.Shell.Open())
	}
}
