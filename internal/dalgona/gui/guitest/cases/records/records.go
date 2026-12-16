//go:build gui

package records

import (
	"image"
	"strconv"
	"strings"
	"testing"

	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const turnID = "turn-1"

type route struct {
	component int
	name      string
}

type item struct {
	kind   string
	meta   map[string]any
	fields []guitest.Field
}

type screen struct {
	items  []item
	active bool
	setup  func(*guitest.Fixture)
	drive  func(*testing.T, *guitest.Rig)
	absent []string
}

func (s screen) history(f *guitest.Fixture) error {
	f.Threads = f.Threads[:1]
	f.Threads[0].Name = "Check the index"
	f.Threads[0].Preview = "Check the index before publishing the catalog."
	turn := rpc.HistoryTurn{
		TurnID: turnID, TurnRevision: "index-revision", ItemsComplete: true, NextItemIndex: len(s.items),
		Status: rpc.StatusCompleted, StartedAt: guitest.BaseUnix - 8, CompletedAt: guitest.BaseUnix - 1, DurationMs: 7000,
	}
	if s.active {
		turn.Status, turn.CompletedAt, turn.DurationMs = rpc.StatusInProgress, 0, 0
		f.Threads[0].Status.Type = "active"
	}
	for i, it := range s.items {
		h, err := f.Item("row-"+strconv.Itoa(i), it.kind, it.meta, it.fields...)
		if err != nil {
			return err
		}
		turn.Items = append(turn.Items, h)
	}
	f.Turns = []rpc.HistoryTurn{turn}
	if s.setup != nil {
		s.setup(f)
	}
	return nil
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func thread(t *testing.T, r *guitest.Rig) *state.ThreadView {
	t.Helper()
	v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
	if !ok || !v.Live {
		t.Fatalf("missing live parent thread %q", guitest.ThreadID)
	}
	return v
}

func visible(r *guitest.Rig, label string) bool {
	area := image.Rectangle{Max: r.Size}
	switch label {
	case "Working", "Waiting", "Done", "Failed", "Declined", "Timed out", "Ask", "1 question":
		area = image.Rectangle{}
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDocument && n.Name == "Transcript" {
				area = n.Bounds
				break
			}
		}
	}
	for _, n := range r.Nodes {
		if n.Desc.Label == label && n.Desc.Bounds.Overlaps(area) {
			return true
		}
	}
	return false
}

func expect(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	err := r.Until("visible facts: "+strings.Join(labels, ", "), func() bool {
		if r.HasLabel("Loading content") || r.HasLabel("Formatting…") {
			return false
		}
		for _, label := range labels {
			if !visible(r, label) {
				return false
			}
		}
		return true
	})
	if err != nil {
		var got []string
		for _, label := range labels {
			if !visible(r, label) {
				got = append(got, label)
			}
		}
		t.Fatalf("%v; missing or clipped: %q", err, got)
	}
}

func click(t *testing.T, r *guitest.Rig, label string) {
	t.Helper()
	n := r.Access.Find(t, label, platform.RoleButton)
	if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("unusable %q action: %+v", label, n)
	}
	require(t, r.Click(label))
}

func rejectLabels(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if r.HasLabel(label) {
			t.Fatalf("unexpected %q at %v", label, r.Size)
		}
	}
}

func recordViewport(r *guitest.Rig) image.Point {
	reference := image.Pt(1280, 800)
	return image.Pt(r.Metric.Dp(unit.Dp(reference.X)), r.Metric.Sp(unit.Sp(reference.Y)))
}

func (u route) scene(name, step string, s screen, labels ...string) cases.Case {
	return cases.Case{
		Component: u.component, Route: u.name, State: name, Step: step,
		Scene: guitest.Scene{Setup: s.history},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			target := r.Size
			r.Size = recordViewport(r)
			s.checkRecords(t, r)
			if s.active {
				require(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
					ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turnID, Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix - 8},
				}))
				require(t, r.Until("active catalog turn", func() bool { return thread(t, r).ActiveTurn == turnID }))
			}
			if s.drive != nil {
				s.drive(t, r)
			}
			expect(t, r, labels...)
			rejectLabels(t, r, s.absent...)
			resize(t, r, target)
			s.checkRecords(t, r)
			if u.component == 38 || u.component == 39 {
				checkOperationView(t, r, labels, s.absent)
			}
		},
	}
}

func (s screen) checkRecords(t *testing.T, r *guitest.Rig) {
	t.Helper()
	v := thread(t, r)
	if r.Shell.Open() != v.Key || !v.HistoryComplete || len(v.Turns) != 1 || v.Turns[0].ID != turnID || len(v.Turns[0].Items) != len(s.items) {
		t.Fatalf("wrong transcript on %v: %+v", r.Shell.Open(), v.Turns)
	}
	for i, want := range s.items {
		want.checkHeader(t, i, v.Turns[0].Items[i].Header)
	}
}

func (want item) checkHeader(t *testing.T, i int, got rpc.ItemHeader) {
	t.Helper()
	if got.Type != want.kind || got.ID != "row-"+strconv.Itoa(i) {
		t.Fatalf("record %d: got %s %q, want %s", i, got.Type, got.ID, want.kind)
	}
	if status, ok := want.meta["status"].(string); ok && string(got.Metadata["status"]) != strconv.Quote(status) {
		t.Fatalf("record %d: status %s, want %q", i, got.Metadata["status"], status)
	}
}

type projection struct {
	surface platform.NodeID
	rows    []platform.NodeID
}

func (p *projection) observe(n platform.SemanticNode) {
	if n.Role == platform.RoleDocument && n.Name == "Transcript" || n.Role == platform.RoleDialog && n.Name == "Full text" {
		p.surface = n.ID
	}
	if n.Value != "" && (n.Role == platform.RoleCode || n.Role == platform.RoleHeading || n.Role == platform.RoleDocument) {
		p.rows = append(p.rows, n.ID)
	}
}

func resize(t *testing.T, r *guitest.Rig, target image.Point) {
	t.Helper()
	if r.Size == target {
		return
	}
	before := r.Access.Tree.Snapshot()
	var projected projection
	for _, n := range r.Access.Nodes {
		projected.observe(n)
	}
	open := r.Shell.Open()
	r.Size = target
	require(t, r.Until("resized transcript", func() bool {
		return r.Shell.Open() == open && !r.HasLabel("Loading content") && !r.HasLabel("Formatting…")
	}))
	after := r.Access.Tree.Snapshot()
	clipped := projected.checkRows(t, before, after, target)
	current := projected.checkSurface(t, before, after, target)
	if target == image.Pt(320, 320) && r.Metric.PxPerSp == 2 && current.Bounds.Dy() > 96 {
		t.Fatalf("compact before frame no longer clips the window to 96 px or less: %v", current.Bounds)
	}
	projected.checkViewport(t, r, current, clipped)
}

func (p projection) checkRows(t *testing.T, before, after *platform.SemanticSnapshot, target image.Point) int {
	t.Helper()
	var clipped int
	for _, id := range p.rows {
		old, found := before.Node(id)
		now, ok := after.Node(id)
		if !found || !ok || now.Value != old.Value || now.Role != old.Role {
			t.Fatalf("resize lost %q (role %d) at %v", old.Value, old.Role, target)
		}
		if now.Bounds.Empty() {
			clipped++
		}
	}
	return clipped
}

func (p projection) checkSurface(t *testing.T, before, after *platform.SemanticSnapshot, target image.Point) platform.SemanticNode {
	t.Helper()
	previous, known := before.Node(p.surface)
	current, found := after.Node(p.surface)
	if !known || !found || previous.Role != current.Role || previous.Name != current.Name || current.Bounds.Empty() || !current.Bounds.In(image.Rectangle{Max: target}) {
		t.Fatalf("resize lost the %q viewport at %v: %v", previous.Name, target, current.Bounds)
	}
	return current
}

func (p projection) checkViewport(t *testing.T, r *guitest.Rig, current platform.SemanticNode, clipped int) {
	t.Helper()
	target, viewport := r.Size, current.Bounds
	total := len(p.rows)
	switch {
	case current.Role == platform.RoleDialog && target.X <= 900 && r.Metric.PxPerSp == 2:
		if total != 1 || clipped != 1 {
			t.Fatalf("expected the full-text viewer's single offscreen source row, got %d of %d offscreen in %v", clipped, total, viewport)
		}
	case target.X >= 900 && total > 0 && clipped == total:
		t.Fatalf("every transcript row is offscreen in %v", viewport)
	}
	t.Logf("before: %d of %d text rows offscreen in %v", clipped, total, viewport)
}

func stream(method, field, first, last string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		for _, part := range []string{first, last} {
			require(t, r.Fixture.Notify(method, rpc.AgentMessageDeltaNotification{
				ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: "row-0", Delta: part,
			}))
		}
		require(t, r.Until("both deltas on the original row", func() bool {
			i := thread(t, r).Turns[0].Items[0]
			return i.Provisional && i.Field == field && string(i.Tail) == first+last
		}))
	}
}
