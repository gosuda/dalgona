//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const interruptFailure = "The runner is busy"

type noticeEvidence struct {
	snapshot *platform.SemanticSnapshot
	failures []string
}

func (e *noticeEvidence) SnapshotChanged(_, next *platform.SemanticSnapshot) {
	e.snapshot = next
}

func (e *noticeEvidence) Announced(n platform.Announcement) {
	if n.Kind == platform.AnnounceFailure {
		e.failures = append(e.failures, n.Text)
	}
}

func notices() []cases.Case {
	sc := guitest.Scene{Setup: interruptFailureOnce}
	return []cases.Case{
		{Component: 7, Route: "notices", State: "failed", Step: "interrupt", Scene: sc, Exercise: failedInterrupt},
		{Component: 7, Route: "notices", State: "retry", Step: "acknowledged", Scene: sc, Exercise: retryInterrupt},
		{Component: 7, Route: "notices", State: "dismissed", Step: "composer-focus", Scene: sc, Exercise: dismissInterrupt},
	}
}

func interruptFailureOnce(f *guitest.Fixture) error {
	attempts := 0
	f.Handlers["turn/interrupt"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var params rpc.TurnInterruptParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		attempts++
		if params.ThreadID != guitest.ThreadID || params.TurnID != turn || attempts > 2 {
			return nil, &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "Unexpected interrupt target or count"}
		}
		if attempts == 1 {
			return nil, &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: interruptFailure}
		}
		return struct{}{}, f.Notify("turn/completed", rpc.TurnCompletedNotification{
			ThreadID: params.ThreadID, Turn: rpc.Turn{ID: params.TurnID, Status: "interrupted", CompletedAt: guitest.BaseUnix},
		})
	}
	return emptyHistory(f)
}

func failActiveInterrupt(t *testing.T, r *guitest.Rig) {
	t.Helper()
	r.Owner.Submit(state.Interrupt{Window: guitest.WindowID, Thread: thread, Turn: turn})
	require(t, r.Until("failed interrupt", func() bool {
		ops := r.View.Mutations()
		return len(ops) == 1 && ops[0].State == state.MutationFailed
	}))
	op := r.View.Mutations()[0]
	if op.Method != "turn/interrupt" || op.Key != keyForDraft || op.Err == nil || op.Err.Error() != interruptFailure {
		t.Fatalf("wrong failure: %+v", op)
	}
}

func failedInterrupt(t *testing.T, r *guitest.Rig) {
	working(t, r)
	var evidence noticeEvidence
	defer r.Access.Tree.Observe(&evidence)()
	failActiveInterrupt(t, r)
	const message = "Interrupt failed: " + interruptFailure
	if len(evidence.failures) != 1 || evidence.failures[0] != message {
		t.Fatalf("interrupt failure announcements: %q", evidence.failures)
	}
	if clippedDock(t, r) {
		if r.HasLabel(message) || r.HasLabel("Retry") || r.HasLabel("Dismiss") {
			t.Fatal("unexpected recovery controls in a zero-height dock")
		}
		return
	}
	evidence.checkVisibleRecovery(t, r, message)
}

func (e *noticeEvidence) checkVisibleRecovery(t *testing.T, r *guitest.Rig, message string) {
	t.Helper()
	if !r.HasLabel(message) || e.snapshot != r.Access.Tree.Snapshot() {
		t.Fatal("missing interrupt cause or accessibility update for recovery actions")
	}
	for _, action := range []string{"Retry", "Dismiss"} {
		n := r.Access.Find(t, action, platform.RoleButton)
		if n.Disabled || r.Size.X > 320 && n.Bounds.Empty() {
			t.Fatalf("unusable recovery action %+v", n)
		}
	}
}

func retryInterrupt(t *testing.T, r *guitest.Rig) {
	failedInterrupt(t, r)
	if clippedDock(t, r) {
		r.Owner.Submit(state.Retry{OperationID: r.View.Mutations()[0].OperationID})
	} else {
		r.Access.Request(t, r.Access.Find(t, "Retry", platform.RoleButton), platform.ActionActivate)
	}
	require(t, r.Until("retry interrupted the original turn", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.ActiveTurn == "" && len(v.Turns) == 1 && v.Turns[0].ID == turn && v.Turns[0].Status == "interrupted" && len(r.View.Mutations()) == 0
	}))
	tag(t, r, "Stopped")
}

func dismissInterrupt(t *testing.T, r *guitest.Rig) {
	failedInterrupt(t, r)
	hidden := clippedDock(t, r)
	if hidden {
		r.Owner.Submit(state.Dismiss{OperationID: r.View.Mutations()[0].OperationID})
	} else {
		r.Access.Request(t, r.Access.Find(t, "Dismiss", platform.RoleButton), platform.ActionActivate)
	}
	require(t, r.Until("dismissed failure", func() bool { return len(r.View.Mutations()) == 0 && !r.HasLabel("Dismiss") }))
	v, ok := r.View.Thread(thread)
	if !ok || v.ActiveTurn != turn || r.Router.Source().Focused(r.Composer.FocusTag()) == hidden {
		t.Fatal("Dismiss must leave the turn running and restore composer focus")
	}
}
