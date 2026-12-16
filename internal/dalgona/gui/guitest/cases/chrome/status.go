//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func tag(t *testing.T, r *guitest.Rig, word string) {
	t.Helper()
	want := "dalgona · " + title + " · " + word
	if got := r.Shell.WindowTitle(shell.Frame{View: r.View, Still: true}); got != want || !r.HasLabel(word) {
		t.Fatalf("window title %q, want %q with corresponding state tag", got, want)
	}
}

func ready(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	v, ok := r.View.Thread(thread)
	if !ok || !v.Live || len(v.Turns) != 0 || v.Thread.Status.Type != "idle" {
		t.Fatal("expected an idle thread with no recorded outcome")
	}
	tag(t, r, "Ready")
}

func working(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	require(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
		ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turn, Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix - 15},
	}))
	require(t, r.Until("active build", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Live && v.ActiveTurn == turn
	}))
	tag(t, r, "Working")
}

func waiting(t *testing.T, r *guitest.Rig) {
	working(t, r)
	require(t, r.Fixture.Notify("thread/status/changed", rpc.ThreadStatusChangedNotification{
		ThreadID: guitest.ThreadID, Seq: 1, Status: rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}},
	}))
	require(t, r.Wait("Waiting · needs approval"))
	tag(t, r, "Waiting")
}

func finishTurn(t *testing.T, r *guitest.Rig, status string) {
	t.Helper()
	final := rpc.Turn{ID: turn, Status: status, StartedAt: guitest.BaseUnix - 15, CompletedAt: guitest.BaseUnix, DurationMs: 15_000}
	if status == rpc.StatusFailed {
		final.Error = &rpc.TurnError{Message: "Build directory is read-only"}
	}
	require(t, r.Fixture.Notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: guitest.ThreadID, Turn: final}))
	require(t, r.Until("recorded outcome", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.ActiveTurn == "" && len(v.Turns) == 1 && v.Turns[0].Status == status
	}))
}

func loseConnection(t *testing.T, r *guitest.Rig, phase client.Phase, connection string) {
	t.Helper()
	require(t, r.Fixture.Phase(guitest.EndpointID, phase))
	require(t, r.Until(connection, func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Phase == phase && !v.Live && v.Offline && r.HasLabel(connection)
	}))
}

func outcomes() []cases.Case {
	var out []cases.Case
	for _, tc := range []struct {
		state, step, status, word string
		phase                     client.Phase
		connection                string
	}{
		{"completed", "done", rpc.StatusCompleted, "Done", client.PhaseConnected, ""},
		{"interrupted", "stopped", "interrupted", "Stopped", client.PhaseConnected, ""},
		{"failed", "turn-error", rpc.StatusFailed, "Failed", client.PhaseConnected, ""},
		{"offline", "unfinished", rpc.StatusInProgress, "Offline", client.PhaseOffline, "Local · Offline"},
		{"offline", "retain-done", rpc.StatusCompleted, "Done", client.PhaseOffline, "Local · Offline"},
		{"reconnecting", "retain-failure", rpc.StatusFailed, "Failed", client.PhaseReconnecting, "Local · Reconnecting"},
	} {
		out = append(out, cases.Case{
			Component: 4, Route: "status", State: tc.state, Step: tc.step, Scene: guitest.Scene{Setup: emptyHistory},
			Exercise: func(t *testing.T, r *guitest.Rig) {
				working(t, r)
				if tc.status != rpc.StatusInProgress {
					finishTurn(t, r, tc.status)
				}
				if tc.phase != client.PhaseConnected {
					loseConnection(t, r, tc.phase, tc.connection)
				}
				v, ok := r.View.Thread(thread)
				if !ok || len(v.Turns) != 1 || v.Turns[0].ID != turn || v.Turns[0].Status != tc.status {
					t.Fatalf("connection phase %v lost the recorded %s turn", tc.phase, tc.status)
				}
				tag(t, r, tc.word)
			},
		})
	}
	return out
}

func queued(t *testing.T, r *guitest.Rig) {
	working(t, r)
	r.Owner.Submit(state.Enqueue{Key: keyForDraft, Draft: state.Draft{Text: followUp, Revision: 1}})
	require(t, r.Until("one queued follow-up", func() bool {
		q := r.View.FollowUps(keyForDraft)
		return len(q) == 1 && q[0].Text == followUp
	}))
	for _, name := range []string{model, "Approval ask", "Sandbox off", "Context 34% used"} {
		r.Access.Find(t, name, platform.RoleButton)
	}
	if r.Size.X > 320 {
		r.Access.Find(t, "1 follow-up queued", platform.RoleButton)
	} else if r.HasLabel("1 follow-up queued") {
		t.Fatal("narrow status band no longer hides the queue count")
	}
}

func details(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	r.Access.Request(t, r.Access.Find(t, "Context 34% used", platform.RoleButton), platform.ActionActivate)
	require(t, r.Wait("Close", "model "+model))
	if r.Size.X > 320 && r.Metric.PxPerSp == 1 {
		require(t, r.Wait("effort high", "approval ask", "sandbox off", "folder /workspace/dalgona", "1 follow-up queued", "context 34% used", "mark dalgona · intact · Ready"))
	}
}

func hideStatus(f *guitest.Fixture) error {
	f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
		return jsontext.Value(`{"settings":[{"key":"statusHide","value":["model","approval","context","mark"]}]}`), nil
	}
	return emptyHistory(f)
}

func hidden(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if got := r.View.Endpoints()[0].StatusHide; !slices.Equal(got, []string{"model", "approval", "context", "mark"}) {
		t.Fatalf("hidden status items: %q", got)
	}
	if r.Access.Find(t, model, platform.RoleButton).Description != "Model" {
		t.Fatal("statusHide removed the model from the header")
	}
	for _, n := range r.Access.Nodes {
		if n.Name == "Approval ask" || n.Name == "Context 34% used" || n.Name == markLabel {
			t.Fatalf("hidden status control remains: %+v", n)
		}
	}
}

func fallback(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	r.Owner.Submit(state.SetThreadSandbox{Thread: thread, Mode: "read-only"})
	require(t, r.Until("requested read-only, effective off", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Sandbox == "read-only" && v.EffectiveSandbox == "off"
	}))
	require(t, r.Wait("sandbox mode: off"))
	if r.Size.X > 320 || r.Metric.PxPerSp == 1 {
		require(t, r.Wait("requested mode: read-only"))
	}
}

func unavailableSandbox(f *guitest.Fixture) error {
	f.Capabilities.Sandbox = &rpc.SandboxCapabilities{Backend: "local", UnavailableCause: "not installed", OuterSandbox: true}
	return nil
}

func unavailable(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if r.Shell.Open() != (state.ThreadKey{}) || r.View.Endpoints()[0].Capabilities.Sandbox.Available {
		t.Fatal("expected no thread and an unavailable sandbox backend")
	}
	require(t, r.Wait("sandbox mode: off"))
	if r.Size.X > 320 {
		require(t, r.Wait("requested mode: workspace-write", "backend: local (unavailable: not installed)", "outer sandbox: yes"))
	}
}

func emptyMark(t *testing.T, r *guitest.Rig) {
	emptyWindow(t, r)
	for _, n := range r.Nodes {
		if n.Desc.Label == markLabel && n.Desc.Description == "Ready" && n.Desc.Bounds.Dx() == 48 && n.Desc.Bounds.Dy() == 48 {
			return
		}
	}
	t.Fatal("missing 48 dp Ready mark in the empty workspace")
}

func checkMark(t *testing.T, r *guitest.Rig, variant, word string) {
	t.Helper()
	mark := r.Access.Find(t, markLabel, platform.RoleButton)
	status := r.Access.Find(t, "Status "+word, platform.RoleButton)
	if mark.Description != "mark · "+variant+" · "+word || status.Description != "status · "+variant+" · "+word {
		t.Fatalf("candy and plain status disagree: %q and %q", mark.Description, status.Description)
	}
	if r.Size.X > 320 && (mark.Bounds.Dx() < 24 || mark.Bounds.Dy() < 24) {
		t.Fatalf("undersized header mark: %v", mark.Bounds)
	}
}

func highContext(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	require(t, r.Fixture.Notify("thread/tokenUsage/updated", rpc.ThreadTokenUsageUpdatedNotification{
		ThreadID: guitest.ThreadID, TurnID: "turn-1", TokenUsage: rpc.ThreadTokenUsage{ModelContextWindow: 200_000, EstimatedContextTokens: new(170_000)},
	}))
	require(t, r.Wait("Context 85% used"))
	checkMark(t, r, "hairline-crack", "High context · 85%+")
}

func verified(t *testing.T, r *guitest.Rig) {
	working(t, r)
	finishTurn(t, r, rpc.StatusCompleted)
	require(t, r.Fixture.Notify("dalgona/turn/judged", rpc.TurnJudgedNotification{
		ThreadID: guitest.ThreadID, TurnID: turn, Verdict: "clean", Summary: "All build checks passed",
	}))
	require(t, r.Until("clean review of completed build", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && len(v.Turns) == 1 && v.Turns[0].Review != nil && v.Turns[0].Review.Verdict == "clean"
	}))
	tag(t, r, "Done")
	checkMark(t, r, "stamped-clean", "Verified")
}
