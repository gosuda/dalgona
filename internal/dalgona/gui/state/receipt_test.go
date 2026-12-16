package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func receiptView(link client.Link, rows []ThreadSummary, holders ...*ThreadView) *View {
	return Snapshot{
		Endpoints: []EndpointView{waitingEndpoint(link)}, Threads: holders,
		Lanes: map[client.EndpointID]LaneView{link.Endpoint: {Loaded: true, Rows: rows}},
	}.View()
}

func expectReceiptSummary(t *testing.T, v *View, key ThreadKey, want ThreadSummary) {
	t.Helper()
	if got, ok := v.Summary(key); !ok || got != want {
		t.Errorf("summary for %+v = %+v (present %t), want %+v", key, got, ok, want)
	}
	if rows := v.Navigation(key.Endpoint); len(rows) != 1 || rows[0] != want {
		t.Errorf("navigation for %s = %+v, want only %+v", key.Endpoint, rows, want)
	}
}

func TestWaitingFamiliesRouteFreshSummaryWithoutSupportedReceipt(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 5}
	root := ThreadKey{Endpoint: link.Endpoint, Thread: "root"}
	key := ThreadKey{Endpoint: link.Endpoint, Thread: "worker"}
	row := ThreadSummary{ID: key.Thread, ParentThreadID: root.Thread, Status: ThreadStatus{Type: "active", Wait: AnswerWait}}
	request := RequestKey{Thread: key, Request: "r1"}
	check := func(t *testing.T, holder *ThreadView) []Decision {
		t.Helper()
		v := receiptView(link, []ThreadSummary{row}, holder)
		expectReceiptSummary(t, v, key, row)
		want := WaitingFamily{Root: root, Target: key}
		if families := v.WaitingFamilies(); !v.Incomplete() || len(families) != 1 || families[0] != want {
			t.Errorf("summary coverage incomplete %t, families %+v, want incomplete with only %+v", v.Incomplete(), families, want)
		}
		return v.PendingDecisions()
	}
	t.Run("reconnected", func(t *testing.T) {
		old := client.Link{Endpoint: link.Endpoint, Generation: 4}
		holder := waitingHolder(old, key, RequestView{Key: request, Method: "item/tool/requestUserInput", Arrival: 3, Actionable: true})
		holder.Thread.Status = ThreadStatus{Type: "idle"}
		if pending := check(t, holder); len(pending) != 0 {
			t.Errorf("reconnected lane retained old decisions %+v", pending)
		}
	})
	t.Run("unsupported", func(t *testing.T) {
		other := RequestView{Key: request, Method: "item/tool/unknown", Arrival: 8, Actionable: true}
		pending := check(t, waitingHolder(link, key, other))
		if len(pending) != 1 {
			t.Fatalf("unsupported receipt must remain visible, got %+v", pending)
		}
		requireWaitingReceipt(t, &pending[0], link, request, 8)
	})
}

func TestSummaryAndNavigationAgreeOnLiveMetadataAndPreviewFallback(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 5}
	key := ThreadKey{Endpoint: link.Endpoint, Thread: "work"}
	holder := waitingHolder(link, key)
	holder.Thread = ThreadSummary{ID: key.Thread, Name: "Renamed", Preview: "Live", UpdatedAt: 20, Status: ThreadStatus{Type: "active"}}
	for _, tc := range []struct {
		listedPreview, wantPreview string
		listedAt, wantAt           int64
	}{
		{"Listed", "Listed", 10, 20},
		{"", "Live", 30, 30},
	} {
		listed := ThreadSummary{ID: key.Thread, Name: "Original", Preview: tc.listedPreview, UpdatedAt: tc.listedAt, Status: ThreadStatus{Type: "idle"}}
		want := holder.Thread
		want.Preview, want.UpdatedAt = tc.wantPreview, tc.wantAt
		expectReceiptSummary(t, receiptView(link, []ThreadSummary{listed}, holder), key, want)
	}
}

func expectDuplicateReceipt(t *testing.T, d *Decision, link client.Link, want RequestView) {
	t.Helper()
	requireWaitingReceipt(t, d, link, want.Key, want.Arrival)
	if d.Answered != want.Answered || d.Actionable != want.Actionable {
		t.Errorf("receipt from %+v: answered %t, actionable %t, want %t, %t", d.Holder, d.Answered, d.Actionable, want.Answered, want.Actionable)
	}
	if want.Warning != nil && (d.Warning == nil || *d.Warning != *want.Warning) {
		t.Errorf("correction warning %+v, want %+v", d.Warning, want.Warning)
	}
}

func TestWaitingFamiliesOnlyActionableCorrectionReleasesDuplicateSentReceipt(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 5}
	root := ThreadKey{Endpoint: link.Endpoint, Thread: "root"}
	child := ThreadKey{Endpoint: link.Endpoint, Thread: "worker"}
	ask := RequestView{Key: RequestKey{Thread: child, Request: "ask"}, Method: "item/tool/requestUserInput", Arrival: 13, Actionable: true}
	sent, corrected := ask, ask
	sent.Answered, sent.Actionable = true, false
	corrected.Warning = &AnswerWarning{Field: "answers.q1.text", Reason: "invalid_answer", Message: "Choose a number in range"}
	loading := corrected
	loading.Actionable, loading.Loading = false, true
	for _, tc := range []struct {
		name                 string
		parent, direct, want RequestView
		eligible             int
	}{
		{"parent sent", sent, ask, sent, 0},
		{"child sent", ask, sent, sent, 0},
		{"correction loading", sent, loading, sent, 0},
		{"parent corrected", corrected, sent, corrected, 1},
		{"child corrected", sent, corrected, corrected, 1},
	} {
		parent := waitingHolder(link, root, tc.parent)
		direct := waitingHolder(link, child, tc.direct)
		direct.Thread.ParentThreadID = root.Thread
		for _, holders := range [][]*ThreadView{{parent, direct}, {direct, parent}} {
			v := receiptView(link, nil, holders...)
			pending, families := v.PendingDecisions(), v.WaitingFamilies()
			if len(pending) != 1 || len(families) != 1 {
				t.Errorf("%s, first holder %+v: want one receipt and one family, got %d decisions and %+v", tc.name, holders[0].Key, len(pending), families)
				continue
			}
			if got := families[0].ActionableCount; got != tc.eligible {
				t.Errorf("%s, first holder %+v: %d actionable, want %d", tc.name, holders[0].Key, got, tc.eligible)
			}
			head := requireWaitingHead(t, families[0], root, root, 1)
			expectDuplicateReceipt(t, head, link, tc.want)
			expectDuplicateReceipt(t, &pending[0], link, tc.want)
		}
	}
}
