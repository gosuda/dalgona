//go:build gui

package history

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	createdID = "thread-release"
	createdAt = "/workspace/release"
	refusal   = "The journal is read-only"
)

type workflow struct {
	component int
	route     string
	title     string
	action    string
	busy      string
	method    string
	selection string
	target    target
}

type target struct {
	Thread string `json:"threadId"`
	Last   string `json:"lastTurnId"`
	Leaf   string `json:"turnId"`
	Before string `json:"beforeTurnId"`
	Model  string `json:"model"`
	Cwd    string `json:"cwd"`
}

var workflows = []workflow{
	{28, "new", "Start a new thread?", "Start thread", "Starting", "thread/start", "", target{Model: "claude-sonnet-4", Cwd: createdAt}},
	{29, "compact", "Compact the context", "Compact", "Compacting", "thread/compact/start", "", target{Thread: guitest.ThreadID}},
	{29, "clear", "Clear the model context?", "Clear context", "Clearing", rpc.MethodThreadClear, "", target{Thread: guitest.ThreadID}},
	{30, "fork", "Fork at a turn", "Fork here", "Forking", "thread/fork", firstTurn, target{Thread: guitest.ThreadID, Last: "turn-0"}},
	{31, "tree", "Move to another branch", "Switch branch", "Switching", "dalgona/thread/leaf/set", otherTurn, target{Thread: guitest.ThreadID, Leaf: "turn-alt"}},
	{32, "revert", "Rewind to a turn", "Rewind", "Rewinding", "thread/revert", lastTurn, target{Thread: guitest.ThreadID, Before: "turn-1"}},
}

func (a workflow) setup(outcome string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if a.selection != "" {
			f.Handlers[treeMethod] = branches
		}
		if a.route == "new" {
			f.Dialogs = &picker{}
		}
		if outcome == "confirmation" {
			return nil
		}
		f.Capabilities.ReceiptMethods = append(f.Capabilities.ReceiptMethods, a.method)
		var dispatched atomic.Bool
		f.ObserveOperation = func(link client.Link, op rpc.Operation) {
			dispatched.Store(link.Endpoint == source.Endpoint && op.Method == a.method && op.OperationID != "")
		}
		a.serveOperation(f, outcome, &dispatched)
		return nil
	}
}

func (a workflow) serveOperation(f *guitest.Fixture, outcome string, dispatched *atomic.Bool) {
	created := rpc.Thread{ID: createdID, Name: "Release notes", Cwd: createdAt, Model: "claude-sonnet-4", UpdatedAt: guitest.BaseUnix}
	if outcome == "success" {
		a.historyAfter(f, created)
	}
	f.Handlers[a.method] = func(ctx context.Context, params jsontext.Value) (any, error) {
		var got target
		if err := json.Unmarshal(params, &got); err != nil {
			return nil, err
		}
		if !dispatched.Load() || got != a.target {
			return nil, failed(fmt.Sprintf("wrong %s target: %+v", a.route, got))
		}
		switch outcome {
		case "busy":
			return hold(ctx, params)
		case "failed":
			return nil, failed(refusal)
		}
		if a.route == "new" || a.route == "fork" {
			return rpc.ThreadStartResponse{Thread: created, Cwd: created.Cwd, Model: created.Model}, nil
		}
		return rpc.ThreadReadResponse{Thread: f.Threads[0]}, nil
	}
}

func (a workflow) operationCase(outcome string) cases.Case {
	sc := guitest.Scene{Panel: a.route, Label: a.action, Draft: draft}
	if a.route == "revert" {
		sc.Panel, sc.Label = "", ""
	}
	step := "confirm"
	if outcome == "confirmation" {
		step = "review"
	}
	sc.Setup = a.setup(outcome)
	return cases.Case{
		Component: a.component, Route: a.route, State: outcome, Step: step, Scene: sc,
		Exercise: func(t *testing.T, r *guitest.Rig) {
			a.review(t, r)
			if outcome == "confirmation" {
				return
			}
			result := &operationResult{dialog: r.Access.Find(t, a.title, platform.RoleDialog).ID}
			defer r.Access.Tree.Observe(result)()
			require(t, r.Click(a.action))
			switch outcome {
			case "busy":
				require(t, r.Wait(a.busy))
				button(t, r, a.busy, true)
				if n, ok := r.Button(a.busy); !ok || n.Desc.Description != "Working" {
					t.Fatalf("%s does not report work in progress", a.route)
				}
			case "failed":
				a.checkFailure(t, r)
			case "success":
				a.checkSuccess(t, r, result)
			}
			checkDraft(t, r)
		},
	}
}

func (a workflow) review(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if a.route == "revert" {
		r.Shell.OpenPanel(shell.Route{Panel: a.route, Thread: source, Turn: a.target.Before})
		require(t, r.Wait(lastTurn))
	}
	control(t, r, a.title, platform.RoleDialog)
	switch a.route {
	case "new":
		require(t, r.Until("selected model", func() bool { return r.View.Endpoints()[0].Config.Model == a.target.Model }))
		chosen(t, r, "Local Connected")
		chooseFolder(t, r, platform.DialogResult{Files: []string{createdAt}})
	case "clear", "compact":
		if !r.HasLabel("Earlier turns stay") {
			t.Fatalf("%s did not explain retained history", a.route)
		}
	case "tree", "fork":
		expose(t, r, a.action, a.selection)
		activate(t, r, control(t, r, a.selection, platform.RoleRadioButton))
		chosen(t, r, a.selection)
	case "revert":
		chosen(t, r, a.selection)
		reveal(t, r, a.action, "Rewind to before: Polish")
	}
	button(t, r, a.action, false)
	checkDraft(t, r)
}

func (a workflow) checkFailure(t *testing.T, r *guitest.Rig) {
	t.Helper()
	label := a.action
	if a.route == "new" {
		label = "Try again"
	}
	require(t, r.Until("action restored after failure", func() bool {
		n, ok := r.Button(label)
		return ok && !n.Desc.Disabled
	}))
	control(t, r, a.title, platform.RoleDialog)
	if a.route == "new" {
		require(t, r.Wait("Working directory: "+createdAt))
	}
	if a.selection != "" {
		chosen(t, r, a.selection)
	}
	reveal(t, r, label, refusal)
	button(t, r, label, false)
	if r.Shell.Open() != source || len(r.View.Notices()) != 0 {
		t.Fatalf("failed %s changed thread or escaped the panel: %+v, %v", a.route, r.Shell.Open(), r.View.Notices())
	}
}

func (a workflow) historyAfter(f *guitest.Fixture, created rpc.Thread) {
	if a.route == "clear" || a.route == "compact" {
		return
	}
	f.Handlers["dalgona/history/open"] = func(_ context.Context, p jsontext.Value) (any, error) {
		var req struct {
			ThreadID string `json:"threadId"`
			Replace  string `json:"replaceHistoryId"`
		}
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, err
		}
		snap := rpc.HistorySnapshot{StreamID: guitest.StreamID, Thread: f.Threads[0], HistoryID: guitest.HistoryID, PathRevision: "original", CutOrdinal: "0"}
		if req.ThreadID == createdID {
			snap.Thread = created
		} else if req.ThreadID != guitest.ThreadID {
			return nil, failed("unknown source thread")
		}
		if req.ThreadID == createdID || req.Replace == guitest.HistoryID {
			snap.HistoryID, snap.PathRevision, snap.CutOrdinal = "updated-history", "updated", "2"
		}
		return snap, nil
	}
	f.Handlers["dalgona/history/page"] = a.historyPage(f.Turns)
}

func (a workflow) historyPage(turns []rpc.HistoryTurn) func(context.Context, jsontext.Value) (any, error) {
	return func(_ context.Context, p jsontext.Value) (any, error) {
		var req struct {
			HistoryID string `json:"historyId"`
		}
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, err
		}
		if req.HistoryID == guitest.HistoryID {
			return rpc.HistoryPage{Turns: turns, PathRevision: "original"}, nil
		}
		page := rpc.HistoryPage{PathRevision: "updated"}
		switch a.route {
		case "tree":
			alt := rpc.HistoryTurn{TurnID: "turn-alt", TurnRevision: "rev-alt", Status: rpc.StatusCompleted, ItemsComplete: true}
			page.Turns = []rpc.HistoryTurn{alt, turns[1]}
		case "fork", "revert":
			page.Turns = turns[1:]
		}
		return page, nil
	}
}

type operationResult struct {
	dialog platform.NodeID
	closed bool
	done   string
}

func (o *operationResult) Announced(n platform.Announcement) {
	if n.Kind == platform.AnnounceCompletion {
		o.done = n.Text
	}
}

func (o *operationResult) SnapshotChanged(_, next *platform.SemanticSnapshot) {
	_, open := next.Node(o.dialog)
	o.closed = !open
}

func (a workflow) destinationReady(r *guitest.Rig, want state.ThreadKey) bool {
	v, ok := r.View.Thread(want)
	return ok && r.Shell.Open() == want && v.Live && v.HistoryComplete && (a.route == "clear" || v.Cut == 2)
}

func (a workflow) checkSuccess(t *testing.T, r *guitest.Rig, result *operationResult) {
	t.Helper()
	want := source
	if a.route == "new" || a.route == "fork" {
		want.Thread = createdID
	}
	require(t, r.Until(a.route+" applied", func() bool {
		return result.closed && a.destinationReady(r, want)
	}))
	v, _ := r.View.Thread(want)
	if want.Thread == createdID && v.Thread.Cwd != createdAt {
		t.Fatalf("opened %q instead of returned directory %q", v.Thread.Cwd, createdAt)
	}
	if a.route == "clear" && (result.done != "Context cleared; thread history kept" || v.Cut != 0) {
		t.Fatal("the window did not announce that clearing kept the journal")
	}
	a.checkPath(t, v)
	readyQuestions(t, r, want)
}

func (a workflow) checkPath(t *testing.T, v *state.ThreadView) {
	t.Helper()
	wantTurns := []string{"turn-0", "turn-1"}
	switch a.route {
	case "new":
		wantTurns = nil
	case "revert", "fork":
		wantTurns = wantTurns[:1]
	case "tree":
		wantTurns[1] = "turn-alt"
	}
	if len(v.Turns) != len(wantTurns) {
		t.Fatalf("%s returned %d turns, want %v", a.route, len(v.Turns), wantTurns)
	}
	for i, id := range wantTurns {
		if v.Turns[i].ID != id {
			t.Fatalf("%s turn %d = %s, want %s", a.route, i, v.Turns[i].ID, id)
		}
	}
}
