//go:build gui

package records

import (
	"image"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func collaboration() []cases.Case {
	advisor, plan, child := route{41, "advisor-note"}, route{42, "plan"}, route{43, "subagents"}
	var out []cases.Case
	for _, note := range []struct{ severity, text string }{
		{"concern", "Two editions share the same title."},
		{"blocker", "The draft omits a published entry."},
		{"info", "The index is sorted by title."},
	} {
		out = append(out, advisor.scene(note.severity, "recorded", screen{
			items: []item{{rpc.KindDynamic, map[string]any{"tool": "advisor", "status": rpc.StatusCompleted}, []guitest.Field{
				{Name: "arguments", JSON: true, Data: `{"advisor":"editor","severity":"` + note.severity + `"}`},
				{Name: "contentItems", JSON: true, Data: `[{"type":"inputText","text":"` + note.text + `\nCompare the printed catalog."}]`},
			}}},
		}, "Compare the printed catalog.", "advisor editor · "+note.severity+":", note.text))
	}
	return append(out,
		plan.scene("in-progress", "current-step", screen{active: true, drive: workingPlan},
			"Working · Check titles", "Plan", "Done · Read index", "Pending · Report counts"),
		plan.scene("completed", "replacement", screen{active: true, drive: finishPlan, absent: []string{"Working · Check titles", "Pending · Report counts"}},
			"Done · Report counts", "Done · Read index", "Done · Check titles"),
		child.scene("unavailable", "identifier", screen{drive: func(t *testing.T, r *guitest.Rig) {
			spawn(t, r, "catalog-child")
			if _, ok := r.View.Summary(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: "catalog-child"}); ok {
				t.Fatal("unexpected metadata for an unlisted child")
			}
		}}, "catalog-child · Unknown", "Subagents", "Open"),
		child.scene("waiting", "promoted", screen{setup: childThreads, drive: func(t *testing.T, r *guitest.Rig) {
			spawn(t, r, "counter")
			expect(t, r, "Count titles · Working", "Agents · 0 waiting · 1 working")
			spawn(t, r, "editor")
			expect(t, r, "Agents · 1 waiting · 1 working")
			r.Access.Find(t, "Agents · 1 waiting · 1 working", platform.RoleButton)
		}}, "Review dates · Waiting · needs approval", "Count titles · Working", "Open", "Agents · 1 waiting · 1 working"),
		child.scene("failed", "dock", screen{setup: childThreads, drive: func(t *testing.T, r *guitest.Rig) {
			spawn(t, r, "archivist")
		}}, "Read archive · Failed", "Open", "Agents · 0 waiting · 0 working · 1 failed"),
		cases.Case{
			Component: child.component, Route: child.name, State: "working", Step: "open",
			Scene: guitest.Scene{Setup: screen{setup: childThreads}.history}, Exercise: openChild,
		},
	)
}

func openChild(t *testing.T, r *guitest.Rig) {
	target := r.Size
	r.Size = image.Pt(r.Metric.Dp(1280), r.Metric.Sp(800))
	spawn(t, r, "counter")
	expect(t, r, "Count titles · Working", "Open")
	click(t, r, "Open")
	child := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: "counter"}
	require(t, r.Until("working child and its parent link", func() bool {
		v, ok := r.View.Thread(child)
		return ok && r.Shell.Open() == child && v.Live && v.HistoryComplete && v.Thread.ParentThreadID == guitest.ThreadID
	}))
	expect(t, r, "Back to Check the index", "Count titles")
	r.Access.Find(t, "Back to Check the index", platform.RoleButton)
	resize(t, r, target)
}

func workingPlan(t *testing.T, r *guitest.Rig) {
	updatePlan(t, r, []rpc.TurnPlanStep{
		{Step: "Read index", Status: rpc.StatusCompleted},
		{Step: "Check titles", Status: rpc.StatusInProgress},
		{Step: "Report counts", Status: "pending"},
	}, "Working · Check titles")
}

func finishPlan(t *testing.T, r *guitest.Rig) {
	workingPlan(t, r)
	updatePlan(t, r, []rpc.TurnPlanStep{
		{Step: "Read index", Status: rpc.StatusCompleted},
		{Step: "Check titles", Status: rpc.StatusCompleted},
		{Step: "Report counts", Status: rpc.StatusCompleted},
	})
}

func updatePlan(t *testing.T, r *guitest.Rig, steps []rpc.TurnPlanStep, wantCurrent ...string) {
	t.Helper()
	require(t, r.Fixture.Notify("turn/plan/updated", rpc.TurnPlanUpdatedNotification{ThreadID: guitest.ThreadID, TurnID: turnID, Plan: steps}))
	require(t, r.Until("current plan revision", func() bool { return slices.Equal(thread(t, r).Turns[0].Plan, steps) }))
	var current []string
	for _, n := range r.Nodes {
		if n.Desc.Selected && n.Desc.Description == "current step" {
			current = append(current, n.Desc.Label)
		}
	}
	if !slices.Equal(current, wantCurrent) {
		t.Fatalf("current steps: got %q, want %q", current, wantCurrent)
	}
}

func childThreads(f *guitest.Fixture) {
	for _, child := range []rpc.Thread{
		{ID: "counter", Name: "Count titles", Status: rpc.ThreadStatus{Type: "active"}},
		{ID: "editor", Name: "Review dates", Status: rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}},
		{ID: "archivist", Name: "Read archive", Status: rpc.ThreadStatus{Type: "systemError"}},
	} {
		child.ParentThreadID, child.Cwd = guitest.ThreadID, "/workspace/dalgona"
		child.CreatedAt, child.UpdatedAt = guitest.BaseUnix-5, guitest.BaseUnix
		f.Threads = append(f.Threads, child)
	}
}

func spawn(t *testing.T, r *guitest.Rig, id string) {
	t.Helper()
	before := len(thread(t, r).Children)
	require(t, r.Fixture.Notify("dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: guitest.ThreadID, ChildID: id, Cwd: "/workspace/dalgona"}))
	require(t, r.Until("child attached to the open parent", func() bool {
		children := thread(t, r).Children
		return len(children) == before+1 && children[before].Thread == (state.ThreadKey{Endpoint: guitest.EndpointID, Thread: id})
	}))
}
