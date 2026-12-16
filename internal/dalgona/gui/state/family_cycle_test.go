package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestCyclicParentsCannotMergeUnrelatedDecisions(t *testing.T) {
	t.Parallel()
	link := client.Link{Endpoint: "lab", Generation: 7}
	makeThread := func(id, parent string, arrival uint64) *ThreadView {
		key := ThreadKey{Endpoint: link.Endpoint, Thread: id}
		return &ThreadView{
			Key: key, Link: link, Live: true,
			Thread: ThreadSummary{ID: id, ParentThreadID: parent},
			Requests: []RequestView{{
				Key: RequestKey{Thread: key, Request: id}, Arrival: arrival,
				Method: "item/fileChange/requestApproval", Actionable: true,
			}},
		}
	}
	a, b := makeThread("a", "b", 3), makeThread("b", "a", 2)
	child := makeThread("worker", "a", 1)
	ep := EndpointView{ID: link.Endpoint, Phase: client.PhaseConnected, Live: true, Link: link}
	for _, threads := range [][]*ThreadView{{a, b, child}, {child, b, a}} {
		v := Snapshot{Endpoints: []EndpointView{ep}, Threads: threads}.View()
		families := v.WaitingFamilies()
		if len(families) != 2 || families[0].Root != a.Key || families[0].Count != 2 || families[1].Root != b.Key || families[1].Count != 1 {
			t.Fatalf("expected separate a and b with worker still under a, got %+v", families)
		}
		if families[0].Head.Key.Thread != child.Key || families[1].Head.Key.Thread != b.Key {
			t.Fatalf("earliest requests lost their senders: %v and %v", families[0].Head.Key, families[1].Head.Key)
		}
		requireCycleIsolation(t, v, a.Key, b.Key, child.Key)
	}
}

func requireCycleIsolation(t *testing.T, v *View, a, b, child ThreadKey) {
	t.Helper()
	if !v.InBranch(a, child) || v.InBranch(b, child) || v.InBranch(child, a) || v.InBranch(a, b) {
		t.Fatalf("cycle crossed the open branch for %v, %v and %v", a, b, child)
	}
}
