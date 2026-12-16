//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	title     = "Build report"
	draft     = "Check the release notes"
	turn      = "turn-build"
	model     = "claude-sonnet-4"
	followUp  = "Summarize the results"
	markLabel = "dalgona: a caramel candy stamped with a crescent moon and the rabbit Gona"
)

var (
	thread      = state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}
	keyForDraft = state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
)

func Cases() []cases.Case {
	idle := guitest.Scene{Setup: emptyHistory}
	moving := guitest.Scene{Setup: emptyHistory, Moving: true}
	out := []cases.Case{
		{Component: 1, Route: "shell", State: "empty", Step: "connected", Scene: guitest.Scene{Empty: true}, Exercise: emptyWindow},
		{Component: 1, Route: "shell", State: "empty", Step: "idle-recovery", Scene: guitest.Scene{Empty: true}, Exercise: idleWindow},
		{Component: 1, Route: "shell", State: "loading", Step: "open-thread", Scene: guitest.Scene{Empty: true, Setup: pendingHistory}, Exercise: loading},
		{Component: 1, Route: "shell", State: "active", Step: "menu-focused", Scene: idle, Exercise: menu},
		{Component: 1, Route: "shell", State: "active", Step: "menu-pressed", Scene: moving, Exercise: menuPressed},
		{Component: 1, Route: "shell", State: "active", Step: "sidebar-opening", Scene: moving, Exercise: sidebarOpening},
		{Component: 1, Route: "shell", State: "active", Step: "inspect-tooltip", Scene: idle, Exercise: tooltip},
		{Component: 1, Route: "shell", State: "switch", Step: "queued-guard", Scene: idle, Exercise: switchGuard},
		{Component: 1, Route: "shell", State: "close", Step: "draft-guard", Scene: guitest.Scene{Setup: emptyHistory, Draft: draft}, Exercise: closeGuard},
		{Component: 1, Route: "shell", State: "close", Step: "keep-open", Scene: guitest.Scene{Setup: emptyHistory, Draft: draft}, Exercise: keepOpen},
		{Component: 1, Route: "shell", State: "active", Step: "switch-thread", Scene: idle, Exercise: switchThread},
		{Component: 4, Route: "status", State: "idle", Step: "ready", Scene: idle, Exercise: ready},
		{Component: 4, Route: "status", State: "active", Step: "working", Scene: idle, Exercise: working},
		{Component: 4, Route: "status", State: "waiting", Step: "approval", Scene: idle, Exercise: waiting},
		{Component: 5, Route: "status", State: "queued", Step: "band", Scene: idle, Exercise: queued},
		{Component: 5, Route: "status", State: "queued", Step: "details", Scene: idle, Exercise: details},
		{Component: 5, Route: "status", State: "hidden", Step: "model-retained", Scene: guitest.Scene{Setup: hideStatus}, Exercise: hidden},
		{Component: 5, Route: "status", State: "display-mode", Step: "high-contrast-opaque-still", HighContrast: true, Scene: guitest.Scene{Setup: emptyHistory, Opaque: true}, Exercise: working},
		{Component: 5, Route: "sandbox", State: "fallback", Step: "requested-and-effective", Scene: guitest.Scene{Setup: emptyHistory, Panel: "sandbox", Label: "Close"}, Exercise: fallback},
		{Component: 5, Route: "sandbox", State: "unavailable", Step: "outer-sandbox", Scene: guitest.Scene{Empty: true, Setup: unavailableSandbox, Panel: "sandbox", Label: "Close"}, Exercise: unavailable},
		{Component: 6, Route: "mark", State: "intact", Step: "empty-window", Scene: guitest.Scene{Empty: true, Opaque: true}, Exercise: emptyMark},
		{Component: 6, Route: "mark", State: "hairline-crack", Step: "high-context", Scene: idle, Exercise: highContext},
		{Component: 6, Route: "mark", State: "stamped-clean", Step: "verified", Scene: idle, Exercise: verified},
	}
	out = append(out, outcomes()...)
	out = append(out, notices()...)
	return append(out, notifications()...)
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func emptyHistory(f *guitest.Fixture) error {
	f.Threads[0].Name = title
	f.Turns = nil
	return nil
}

func connected(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Until("Local configuration and navigation", func() bool {
		ep := r.View.Endpoints()[0]
		return ep.ID == guitest.EndpointID && ep.Live && ep.Config.Model == model && len(ep.Models) > 0 && ep.Models[0].ID == model && ep.Settings != nil && ep.SettingsErr == nil && r.View.Lane(ep.ID).Loaded
	}))
}

func emptyWindow(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if r.Shell.Open() != (state.ThreadKey{}) || len(r.View.Threads()) != 0 || !r.HasLabel("Pick a thread or start a new one") || r.HasLabel("Connect Local") {
		t.Fatal("empty connected window did not offer a new thread without opening one")
	}
}

func idleWindow(t *testing.T, r *guitest.Rig) {
	emptyWindow(t, r)
	require(t, r.Fixture.Phase(guitest.EndpointID, client.PhaseIdle))
	require(t, r.Until("idle endpoint", func() bool { return r.View.Endpoints()[0].Phase == client.PhaseIdle }))
	if r.HasLabel("offline after") || r.Access.Find(t, "Connect Local", platform.RoleButton).Disabled {
		t.Fatal("idle eviction must offer Connect without a connection loss notice")
	}
}

func pendingHistory(f *guitest.Fixture) error {
	f.Threads = []rpc.Thread{{ID: guitest.ThreadID, Name: title, Model: model, Status: rpc.ThreadStatus{Type: "notLoaded"}}}
	f.Handlers["dalgona/history/open"] = func(ctx context.Context, _ jsontext.Value) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil
}

func loading(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	r.Shell.Show(thread)
	require(t, r.Until("opening Build report", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Opening && !v.HistoryComplete && !v.Live && r.Shell.Open() == thread
	}))
	if !r.HasLabel("Loading transcript") || r.HasLabel("Context 34% used") {
		t.Fatal("pending history did not replace the live transcript")
	}
}

func menu(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if r.Size.X <= int(theme.ShellStackWidth) {
		require(t, r.Click("Show sidebar"))
		require(t, r.Wait("Menu"))
	}
	require(t, r.Click("Menu"))
	require(t, r.Wait("Settings"))
	trigger := r.Access.Find(t, "Menu", platform.RoleButton)
	first := r.Access.Find(t, "Model", platform.RoleMenuItem)
	if !trigger.Expanded || !trigger.Expandable || first.Bounds.Empty() || r.Access.Tree.Snapshot().Focus() != first.ID {
		t.Fatalf("Menu did not open with focus on Model: %+v, %+v", trigger, first)
	}
}

func tooltip(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	b := r.Access.Find(t, "Inspect", platform.RoleButton).Bounds
	if b.Empty() || !b.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Inspect has no pointer target: %v", b)
	}
	center := b.Min.Add(b.Max).Div(2)
	require(t, r.Input(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(center.X), float32(center.Y))}))
	require(t, r.Advance(0))
	const hint = "Show inspection drawer ("
	if r.HasLabel(hint) {
		t.Fatal("Inspect tooltip appeared before its delay")
	}
	require(t, r.Advance(chrome.TooltipDelay))
	if !r.HasLabel(hint) || r.Access.Find(t, "Inspect", platform.RoleButton).Expanded {
		t.Fatal("hover must show the Inspect shortcut without opening the drawer")
	}
}

func switchGuard(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	r.Shell.Show(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: r.Fixture.Threads[1].ID})
	require(t, r.Wait("Discard queued follow-ups?", "Keep thread"))
	keep := r.Access.Find(t, "Keep thread", platform.RoleButton)
	if r.Shell.Open() != thread || len(r.View.FollowUps(keyForDraft)) != 1 || r.Access.Tree.Snapshot().Focus() != keep.ID {
		t.Fatal("switch must preserve the current thread and queue while Keep thread has focus")
	}
}

func switchThread(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	next := r.Fixture.Threads[2]
	to := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: next.ID}
	r.Shell.Show(to)
	require(t, r.Until("replacement subscription", func() bool {
		_, old := r.View.Thread(thread)
		v, ok := r.View.Thread(to)
		return !old && ok && v.Live && v.HistoryComplete && v.Thread.ID == to.Thread && r.Shell.Open() == to
	}))
	r.Access.Find(t, "Rename "+next.Name, platform.RoleButton)
}

func closeGuard(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if r.View.Draft(keyForDraft).Text != draft || !r.Shell.Closing(r.View, shell.CloseScope{}) {
		t.Fatal("unsent draft did not guard window close")
	}
	require(t, r.Wait("Close with unsent text?", "Keep open"))
	keep := r.Access.Find(t, "Keep open", platform.RoleButton)
	if r.Access.Tree.Snapshot().Focus() != keep.ID || r.Access.Find(t, "Close anyway", platform.RoleButton).Disabled {
		t.Fatal("close guard did not focus the safe action")
	}
}

func clippedDock(t *testing.T, r *guitest.Rig) bool {
	t.Helper()
	for _, n := range r.Nodes {
		if n.Desc.Label == "Composer dock" {
			hidden := n.Desc.Bounds.Empty()
			want := r.Size.Y == int(theme.WindowMinHeight) && r.Metric.PxPerSp == 2
			if hidden != want {
				t.Fatalf("composer dock %v, want clipped=%t", n.Desc.Bounds, want)
			}
			return hidden
		}
	}
	t.Fatal("missing composer dock landmark")
	return false
}

func keepOpen(t *testing.T, r *guitest.Rig) {
	closeGuard(t, r)
	require(t, r.Key(key.NameEscape, 0))
	wantFocus := !clippedDock(t, r)
	if r.HasLabel("Keep open") || r.Shell.Open() != thread || r.View.Draft(keyForDraft).Text != draft || r.Router.Source().Focused(r.Composer.FocusTag()) != wantFocus {
		t.Fatal("Escape did not retain the draft and focus the visible composer")
	}
}
