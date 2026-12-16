//go:build gui

package navigation

import (
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func showThreads(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if _, collapsed := r.Button("Show sidebar"); collapsed && !r.HasLabel("Thread navigation") {
		require(t, r.Key("B", key.ModShortcut))
	}
	require(t, r.Wait("Hide sidebar"))
	visible(t, r, "Thread navigation", platform.RoleList)
	visible(t, r, "Filter threads", platform.RoleTextField)
}

func checkRows(t *testing.T, r *guitest.Rig, want ...string) {
	t.Helper()
	nav := r.Access.Find(t, "Thread navigation", platform.RoleList)
	var names []string
	for _, n := range r.Access.Nodes {
		if n.Parent == nav.ID && n.Role == platform.RoleButton && n.Selectable && n.Action == "open" {
			names = append(names, n.Name)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("thread rows %q, want %q", names, want)
	}
}

func readyThreads(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	rows := r.Fixture.Threads
	checkRows(t, r, rows[0].Name, rows[1].Name, rows[2].Name)
	first := visible(t, r, rows[0].Name, platform.RoleButton)
	if !first.Selected || r.Shell.Open() != (state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}) {
		t.Fatalf("selected row %q = %t, open thread %v", first.Name, first.Selected, r.Shell.Open())
	}
	last := r.Access.Find(t, rows[2].Name, platform.RoleButton)
	if r.Size == image.Pt(320, 320) {
		if !last.Bounds.Empty() {
			t.Fatalf("compact baseline expected the last row below the fold, got %v", last.Bounds)
		}
	} else if r.Metric.PxPerSp == r.Metric.PxPerDp && last.Bounds.Empty() {
		t.Fatal("last thread missing from the roomy list")
	}
}

func traverseThreads(t *testing.T, r *guitest.Rig) {
	readyThreads(t, r)
	rows := r.Fixture.Threads
	first := r.Access.Find(t, rows[0].Name, platform.RoleButton)
	r.Access.Request(t, first, platform.ActionFocus)
	require(t, r.Advance(0))
	for i, row := range rows {
		if i > 0 {
			require(t, r.Key(key.NameTab, 0))
		}
		target := r.Access.Find(t, row.Name, platform.RoleButton)
		if got := r.Access.Tree.Snapshot().Focus(); got != target.ID {
			t.Fatalf("thread %d: focus %q, want %q", i, got, target.ID)
		}
	}
	require(t, r.Key(key.NameReturn, 0))
	opened(t, r, rows[2])
}

func opened(t *testing.T, r *guitest.Rig, row rpc.Thread) {
	t.Helper()
	want := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: row.ID}
	require(t, r.Until("opened "+row.Name, func() bool {
		v, ok := r.View.Thread(want)
		return r.Shell.Open() == want && ok && v.Live && v.HistoryComplete && v.Thread.ID == row.ID
	}))
	showThreads(t, r)
	if !r.Access.Find(t, row.Name, platform.RoleButton).Selected {
		t.Fatalf("opened %v without selecting its thread row", want)
	}
}

func filter(t *testing.T, r *guitest.Rig, text string) {
	t.Helper()
	field := visible(t, r, "Filter threads", platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Advance(0))
	require(t, r.Input(key.EditEvent{Text: text}))
	got := r.Access.Find(t, field.Name, field.Role)
	if got.Value != text || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("filter value %q with focus %q, want %q in %q", got.Value, r.Access.Tree.Snapshot().Focus(), text, field.ID)
	}
}

func activeHit(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	filter(t, r, "CHROME")
	first := r.Fixture.Threads[0]
	checkRows(t, r, first.Name)
	if !visible(t, r, first.Name, platform.RoleButton).Selected {
		t.Fatal("case-insensitive filter lost the active selection")
	}
}

func workingHit(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	filter(t, r, "macOS")
	working := r.Fixture.Threads[1]
	checkRows(t, r, working.Name)
	row := visible(t, r, working.Name, platform.RoleButton)
	if row.Selected || !strings.HasPrefix(row.Description, "Working") || r.Shell.Open().Thread != guitest.ThreadID {
		t.Fatalf("filtering for work in progress changed the active thread or state: %+v", row)
	}
}

func noHit(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	filter(t, r, "zebra")
	checkRows(t, r)
	if len(r.View.Lane(guitest.EndpointID).Rows) != 3 || r.Shell.Open().Thread != guitest.ThreadID {
		t.Fatal("filtering removed the cached rows or closed the active thread")
	}
}

func waitingThreads(f *guitest.Fixture) error {
	f.Turns = nil
	f.Threads[1].Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	return nil
}

func waitingFamily(t *testing.T, r *guitest.Rig) {
	rows := r.Fixture.Threads
	child := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: rows[1].ID}
	require(t, r.Fixture.Notify("dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{
		ThreadID: guitest.ThreadID, ChildID: child.Thread, Cwd: rows[1].Cwd,
	}))
	r.Owner.Submit(state.OpenView{Window: "child-window", Thread: child})
	require(t, r.Until("subagent awaiting approval", func() bool {
		root, ok := r.View.Thread(r.Shell.Open())
		worker, live := r.View.Thread(child)
		return ok && len(root.Children) == 1 && root.Children[0].Thread == child && live && worker.Live && worker.HistoryComplete
	}))
	showThreads(t, r)
	filter(t, r, "zebra")
	checkRows(t, r, rows[0].Name, rows[1].Name)
	require(t, r.Click("Waiting"))
	checkRows(t, r, rows[0].Name, rows[1].Name)
	pill := visible(t, r, "Waiting", platform.RoleButton)
	root := visible(t, r, rows[0].Name, platform.RoleButton)
	requireWaitingSummary(t, r, child)
	if !strings.Contains(pill.Description, "(active)") || strings.ContainsAny(pill.Description, "0123456789") || !strings.Contains(root.Description, "Subagent waiting · needs approval") {
		t.Fatalf("waiting family: pill %q, parent %q", pill.Description, root.Description)
	}
}

func requireWaitingSummary(t *testing.T, r *guitest.Rig, child state.ThreadKey) {
	t.Helper()
	families := r.View.WaitingFamilies()
	if len(families) != 1 || families[0].Target != child || families[0].Root != r.Shell.Open() || families[0].Head != nil || families[0].Count != 0 || !r.View.Incomplete() || r.View.KnownRequests() != 0 {
		t.Fatalf("waiting summary must open the child without a reply or count: %+v", families)
	}
}

func nextWaiting(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	require(t, r.Key("A", key.ModShortcut|key.ModShift))
	opened(t, r, r.Fixture.Threads[1])
}
