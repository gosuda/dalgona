package agent

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d2lang/d2/d2ast"
	"github.com/d2lang/d2/d2parser"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestTopologyAwaitingApprovalMapsToWaiting(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status event.Status
		want   string
	}{
		{status: event.StatusTurnRunning, want: "running"},
		{status: event.StatusAwaitingApproval, want: "waiting"},
		{status: event.StatusDamaged, want: "failed"},
		{status: event.StatusIdle, want: "done"},
	}
	for _, tc := range cases {
		if got := topologyThreadState(tc.status); got != tc.want {
			t.Fatalf("topologyThreadState(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}
	if got := liveThreadStatusState(event.StatusTurnRunning, false, 1); got != "waiting" {
		t.Fatalf("liveThreadStatusState(turn_running, questions=1) = %q, want waiting", got)
	}
	if got := liveThreadStatusState(event.StatusIdle, true, 0); got != "running" {
		t.Fatalf("liveThreadStatusState(idle, busy=true) = %q, want running", got)
	}
}

func TestHostTopologySnapshotLoadsClosedThreadAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	script := newChildScript(map[string][]response{
		"worker-persist": {yieldData("yp", `"persisted-ok"`)},
	})
	h.model.route = script.route
	h.model.push(calls(call{id: "tp1", name: "task", args: `{"prompt":"worker-persist"}`}), text("done"))
	parent := h.start()
	h.submit(parent, "spawn persisted")
	h.waitIdle(parent)

	if err := h.host.Close(); err != nil {
		t.Fatalf("Close host: %v", err)
	}
	reopened := h.newHost()
	snap, err := reopened.TopologySnapshot(t.Context(), parent.ID())
	if err != nil {
		t.Fatalf("reopened.TopologySnapshot: %v", err)
	}
	if snap.DoneCount != 1 || snap.ActiveCount != 0 || len(snap.Nodes) != 2 {
		t.Fatalf("persisted snapshot = %+v, want done=1 active=0 nodes=2", snap)
	}
	if _, err := reopened.TopologySnapshot(t.Context(), ""); err == nil {
		t.Fatal("TopologySnapshot(\"\") succeeded, want error")
	}
	if _, err := reopened.TopologySnapshot(t.Context(), "missing-thread"); err == nil {
		t.Fatal("TopologySnapshot(missing-thread) succeeded, want error")
	}
}

func TestTopologySnapshotTracksLiveAwaitingApprovalChild(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.model.route = func(raw []byte) (response, bool) {
		body := string(raw)
		if !strings.Contains(body, `"name":"yield"`) {
			return response{}, false
		}
		if strings.Contains(body, `"type":"function_call_output"`) {
			return yieldData("yd", `"child-ok"`), true
		}
		return calls(call{id: "cx1", name: "exec", args: `{"command":"echo hi"}`}), true
	}
	h.model.push(
		calls(call{id: "ct1", name: "task", args: `{"prompt":"child approval check"}`}),
		text("parent complete"),
	)
	parent := h.start()
	parentUpdates := parent.Subscribe()
	defer parent.Unsubscribe(parentUpdates)
	h.submit(parent, "spawn awaiting child")

	childPrompt := awaitTopologyApproval(t, parentUpdates)
	child := waitOpenChild(t, h.host, parent.ID())

	snap, err := parent.TopologySnapshot(t.Context())
	if err != nil {
		t.Fatalf("parent.TopologySnapshot: %v", err)
	}
	assertChildStateAndCounts(t, snap, child.ID(), "waiting", [3]int{1, 0, 0})

	hostSnap, err := h.host.TopologySnapshot(t.Context(), parent.ID())
	if err != nil {
		t.Fatalf("host.TopologySnapshot: %v", err)
	}
	assertChildStateAndCounts(t, hostSnap, child.ID(), "waiting", [3]int{1, 0, 0})

	if err = parent.Answer(childPrompt.RequestID, ReplyAccept); err != nil {
		t.Fatalf("Answer child exec: %v", err)
	}
	h.waitIdle(parent)

	doneSnap, err := parent.TopologySnapshot(t.Context())
	if err != nil {
		t.Fatalf("parent.TopologySnapshot after done: %v", err)
	}
	assertChildStateAndCounts(t, doneSnap, child.ID(), "done", [3]int{0, 1, 0})
}

func awaitTopologyApproval(t *testing.T, updates <-chan Update) ApprovalPrompt {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case update, ok := <-updates:
			if !ok {
				t.Fatal("subscriber closed before approval update")
			}
			if update.Kind == UpdateApproval && !update.Approval.Resolved {
				return update.Approval
			}
		case <-deadline:
			t.Fatal("timed out waiting for approval update")
		}
	}
}

func waitOpenChild(t *testing.T, h *Host, parentID string) *Thread {
	t.Helper()
	return waitOpenChildren(t, h, parentID, 1)[0]
}

func assertChildStateAndCounts(t *testing.T, snap TopologySnapshot, childID, wantState string, wantCounts [3]int) {
	t.Helper()
	gotCounts := [3]int{snap.ActiveCount, snap.DoneCount, snap.FailedCount}
	if gotCounts != wantCounts {
		t.Fatalf("counts = %v, want %v", gotCounts, wantCounts)
	}
	idx := slices.IndexFunc(snap.Nodes, func(n TopologyNode) bool { return n.ID == childID })
	if idx < 0 {
		t.Fatalf("child %q missing from nodes %+v", childID, snap.Nodes)
	}
	if snap.Nodes[idx].State != wantState {
		t.Fatalf("child %q state = %q, want %q", childID, snap.Nodes[idx].State, wantState)
	}
}

func TestRenderTopologyD2QuotesSpecialCharactersAndPaths(t *testing.T) {
	t.Parallel()
	snap := TopologySnapshot{
		Recipe: "boost",
		Nodes: []TopologyNode{
			{ID: "internal/dal/agent/topology.go", Label: `root ${HOME}`, Role: "root", State: "waiting"},
			{ID: "pkg/foo.bar:baz", Label: "line1\nline2 \"quoted\"", Role: "builder", State: "running"},
			{ID: `C:\work\a -> b`, Label: `node $1`, Role: "reviewer", State: "done"},
		},
		Edges: []TopologyEdge{
			{From: "internal/dal/agent/topology.go", To: "pkg/foo.bar:baz", Kind: "spawn"},
			{From: "pkg/foo.bar:baz", To: `C:\work\a -> b`, Kind: `mail "${kind}"`},
		},
	}
	d2Source := RenderTopologyD2(snap)
	ast, err := d2parser.Parse("topology.d2", strings.NewReader(d2Source), nil)
	if err != nil {
		t.Fatalf("d2parser.Parse failed: %v\nsource:\n%s", err, d2Source)
	}
	keys := d2NodeKeySet(ast)
	for _, wantID := range []string{"internal/dal/agent/topology.go", "pkg/foo.bar:baz", `C:\work\a -> b`} {
		if !keys[wantID] {
			t.Fatalf("parsed D2 missing exact key %q; got keys %v\nsource:\n%s", wantID, keys, d2Source)
		}
	}
	if !strings.Contains(d2Source, `\${HOME}`) {
		t.Fatalf("D2Source did not escape substitution in label:\n%s", d2Source)
	}
}

func TestRenderTopologyD2DefaultsAndEmptyEndpoints(t *testing.T) {
	t.Parallel()
	snap := TopologySnapshot{
		Nodes: []TopologyNode{{ID: "n1"}},
		Edges: []TopologyEdge{
			{From: "n1", To: "n2"},
			{From: "", To: "n2", Kind: "skip"},
		},
	}
	d2Source := RenderTopologyD2(snap)
	if !strings.Contains(d2Source, `"n1": "n1 (worker) [pending]"`) {
		t.Fatalf("missing default node formatting in:\n%s", d2Source)
	}
	if !strings.Contains(d2Source, "\"n1\" -> \"n2\"\n") || strings.Contains(d2Source, "skip") {
		t.Fatalf("unexpected edge formatting in:\n%s", d2Source)
	}
	if _, err := d2parser.Parse("defaults.d2", strings.NewReader(d2Source), nil); err != nil {
		t.Fatalf("d2parser.Parse failed: %v\n%s", err, d2Source)
	}
}

func d2NodeKeySet(ast *d2ast.Map) map[string]bool {
	out := make(map[string]bool)
	for _, node := range ast.Nodes {
		if node.MapKey == nil || node.MapKey.Key == nil {
			continue
		}
		if len(node.MapKey.Key.Path) == 1 {
			out[node.MapKey.Key.Path[0].Unbox().ScalarString()] = true
		}
	}
	return out
}

func TestCountTopologyNodesExcludesRoot(t *testing.T) {
	t.Parallel()
	nodes := []TopologyNode{
		{ID: "root-run", Role: "root", State: "running"},
		{ID: "root-wait", Role: "root", State: "waiting"},
		{ID: "root-done", Role: "root", State: "done"},
		{ID: "root-fail", Role: "root", State: "failed"},
		{ID: "w-run", Role: "worker", State: "running"},
		{ID: "w-work", Role: "worker", State: "working"},
		{ID: "w-wait", Role: "worker", State: "waiting"},
		{ID: "w-pend", Role: "worker", State: "pending"},
		{ID: "w-done", Role: "worker", State: "done"},
		{ID: "w-comp", Role: "worker", State: "completed"},
		{ID: "w-fail", Role: "worker", State: "failed"},
		{ID: "w-err", Role: "worker", State: "error"},
	}
	active, done, failed := CountTopologyNodes(nodes)
	if active != 4 || done != 2 || failed != 2 {
		t.Fatalf("CountTopologyNodes = (%d, %d, %d), want (4, 2, 2)", active, done, failed)
	}
}

func TestMergeTopologyOverlaysNodesDeduplicatesEdgesAndRecomputesCounts(t *testing.T) {
	t.Parallel()
	base := TopologySnapshot{
		Nodes: []TopologyNode{
			{ID: "thr-1", Label: "thr-1", Role: "root", State: "waiting"},
			{ID: "w1", Label: "worker-1", Role: "worker", State: "running", Needs: []string{"thr-1"}},
		},
		Edges: []TopologyEdge{
			{From: "thr-1", To: "w1", Kind: "spawn"},
		},
	}
	extra := TopologySnapshot{
		Recipe: "teamwork",
		Nodes: []TopologyNode{
			{ID: "w1", State: "done", Summary: "applied patch", DurationMs: 85},
			{ID: "w2", Label: "pkg/api.go", Role: "reviewer", State: "waiting", Needs: []string{"w1"}, Writes: []string{"pkg/*.go"}},
		},
		Edges: []TopologyEdge{
			{From: "thr-1", To: "w1", Kind: "spawn"},
			{From: "w1", To: "w2", Kind: "needs"},
		},
	}
	merged := MergeTopology(base, extra)
	assertMergedTopology(t, merged, extra)
}

func assertMergedTopology(t *testing.T, merged, extra TopologySnapshot) {
	t.Helper()
	if merged.Recipe != "teamwork" {
		t.Fatalf("Recipe = %q, want teamwork", merged.Recipe)
	}
	if merged.ActiveCount != 1 || merged.DoneCount != 1 || merged.FailedCount != 0 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/0", merged.ActiveCount, merged.DoneCount, merged.FailedCount)
	}
	if len(merged.Nodes) != 3 || len(merged.Edges) != 2 {
		t.Fatalf("nodes=%d edges=%d, want 3 and 2", len(merged.Nodes), len(merged.Edges))
	}
	assertMergedNodeDetails(t, merged, extra)
}

func assertMergedNodeDetails(t *testing.T, merged, extra TopologySnapshot) {
	t.Helper()
	if merged.Nodes[1].Role != "worker" || merged.Nodes[1].State != "done" || merged.Nodes[1].DurationMs != 85 {
		t.Fatalf("overlaid w1 = %+v", merged.Nodes[1])
	}
	merged.Nodes[2].Writes[0] = "mutated"
	if extra.Nodes[1].Writes[0] != "pkg/*.go" {
		t.Fatalf("MergeTopology aliased extra Writes slice: %v", extra.Nodes[1].Writes)
	}
	if _, err := d2parser.Parse("merged.d2", strings.NewReader(merged.D2Source), nil); err != nil {
		t.Fatalf("merged D2Source invalid: %v\n%s", err, merged.D2Source)
	}
}

func TestConcurrentLiveChildTopologySnapshotWithoutLockInversion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gate := make(chan struct{})
	h.model.route = func(raw []byte) (response, bool) {
		if !strings.Contains(string(raw), `"name":"yield"`) {
			return response{}, false
		}
		return response{gate: gate, body: yieldData("yg", `"gated-ok"`).body}, true
	}
	h.model.push(
		calls(
			call{id: "ca", name: "task", args: `{"prompt":"gated-a"}`},
			call{id: "cb", name: "task", args: `{"prompt":"gated-b"}`},
		),
		text("parent complete"),
	)
	parent := h.start()
	h.submit(parent, "spawn gated children")
	h.waitRequests(3)
	children := waitOpenChildren(t, h.host, parent.ID(), 2)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	runConcurrentTopologyProbe(t, ctx, h.host, parent, children)

	close(gate)
	h.waitIdle(parent)

	snap, err := h.host.TopologySnapshot(ctx, parent.ID())
	if err != nil {
		t.Fatalf("final TopologySnapshot: %v", err)
	}
	if snap.ActiveCount != 0 || snap.DoneCount != 2 || snap.FailedCount != 0 {
		t.Fatalf("final counts = %d/%d/%d, want 0/2/0", snap.ActiveCount, snap.DoneCount, snap.FailedCount)
	}
}

func waitOpenChildren(t *testing.T, h *Host, parentID string, want int) []*Thread {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if children := h.loadedChildren(parentID); len(children) >= want {
			return children
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d open children under %s", want, parentID)
	return nil
}

func runConcurrentTopologyProbe(t *testing.T, ctx context.Context, host *Host, parent *Thread, children []*Thread) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for range 4 {
		wg.Go(func() { probeThreadTopology(ctx, parent, errs) })
		wg.Go(func() { probeHostTopology(ctx, host, parent.ID(), errs) })
	}
	wg.Go(func() { renameChildrenLoop(ctx, children) })
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent topology probe error: %v", err)
	}
}

func probeThreadTopology(ctx context.Context, parent *Thread, errs chan<- error) {
	for range 25 {
		snap, err := parent.TopologySnapshot(ctx)
		if err != nil {
			errs <- err
			return
		}
		if snap.ActiveCount != 2 {
			errs <- context.DeadlineExceeded
			return
		}
	}
}

func probeHostTopology(ctx context.Context, host *Host, parentID string, errs chan<- error) {
	for range 25 {
		if _, err := host.TopologySnapshot(ctx, parentID); err != nil {
			errs <- err
			return
		}
		_ = host.Threads()
	}
}

func renameChildrenLoop(ctx context.Context, children []*Thread) {
	for range 25 {
		for _, child := range children {
			_ = child.SetName(ctx, "worker")
		}
	}
}
