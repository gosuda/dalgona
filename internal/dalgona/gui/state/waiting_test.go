package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func waitingEndpoint(link client.Link) EndpointView {
	return EndpointView{ID: link.Endpoint, Link: link, Live: true, Phase: client.PhaseConnected}
}

func waitingHolder(link client.Link, key ThreadKey, requests ...RequestView) *ThreadView {
	return &ThreadView{
		Key: key, Thread: ThreadSummary{ID: key.Thread}, Requests: requests,
		Link: link, Live: true, Phase: client.PhaseConnected,
	}
}

func requireWaitingReceipt(t *testing.T, d *Decision, link client.Link, key RequestKey, arrival uint64) {
	t.Helper()
	if d.RequestView == nil || d.Link != link || d.Key != key || d.Arrival != arrival {
		t.Fatalf("decision on %+v has request %+v, want %+v on %+v at receipt %d", d.Link, d.RequestView, key, link, arrival)
	}
}

func requireWaitingHead(t *testing.T, family WaitingFamily, root, target ThreadKey, count int) *Decision {
	t.Helper()
	if family.Root != root || family.Target != target || family.Count != count {
		t.Fatalf("waiting family %+v, want root %+v targeting %+v with %d unresolved requests", family, root, target, count)
	}
	if family.Head == nil || family.Head.Root != root {
		t.Fatalf("family %+v has no head belonging to %+v", family, root)
	}
	return family.Head
}

func TestWaitingFamiliesOrderDistinctSendersByFirstReceipt(t *testing.T) {
	local := client.Link{Endpoint: "local", Generation: 3}
	box := client.Link{Endpoint: "box", Generation: 8}
	root := ThreadKey{Endpoint: local.Endpoint, Thread: "root"}
	child := ThreadKey{Endpoint: local.Endpoint, Thread: "worker"}
	boxRoot := ThreadKey{Endpoint: box.Endpoint, Thread: "root"}
	boxChild := ThreadKey{Endpoint: box.Endpoint, Thread: "worker"}
	question := RequestKey{Thread: child, Request: "r1"}
	remote := RequestKey{Thread: boxChild, Request: "r1"}
	command := RequestKey{Thread: root, Request: "r2"}
	file := RequestKey{Thread: root, Request: "r1"}
	ask := RequestView{Key: question, Method: "item/tool/requestUserInput", Arrival: 7, Actionable: true}
	parent := waitingHolder(local, root,
		RequestView{Key: file, Method: "item/fileChange/requestApproval", Arrival: 35, Actionable: true},
		ask,
		RequestView{Key: command, Method: "item/commandExecution/requestApproval", Arrival: 26, Actionable: true},
	)
	parent.Children = []Child{{Thread: child}}
	direct := waitingHolder(local, child, ask)
	direct.Thread.ParentThreadID = root.Thread
	other := waitingHolder(box, boxChild, RequestView{Key: remote, Method: "item/tool/requestUserInput", Arrival: 18, Actionable: true})
	other.Thread.ParentThreadID = boxRoot.Thread

	for _, threads := range [][]*ThreadView{{other, parent, direct}, {other, direct, parent}} {
		v := Snapshot{
			Endpoints: []EndpointView{waitingEndpoint(box), waitingEndpoint(local)}, Threads: threads,
			Lanes: map[client.EndpointID]LaneView{
				box.Endpoint:   {Loaded: true, Rows: []ThreadSummary{{ID: boxRoot.Thread}}},
				local.Endpoint: {Loaded: true},
			},
		}.View()
		pending, families := v.PendingDecisions(), v.WaitingFamilies()
		if len(pending) != 4 || len(families) != 2 || v.Incomplete() {
			t.Fatalf("two loaded lanes yielded %d decisions, families %+v, incomplete %t", len(pending), families, v.Incomplete())
		}
		requireWaitingReceipt(t, &pending[0], local, question, 7)
		requireWaitingReceipt(t, &pending[1], box, remote, 18)
		requireWaitingReceipt(t, &pending[2], local, command, 26)
		requireWaitingReceipt(t, &pending[3], local, file, 35)
		requireWaitingReceipt(t, requireWaitingHead(t, families[0], root, root, 3), local, question, 7)
		boxHead := requireWaitingHead(t, families[1], boxRoot, boxChild, 1)
		requireWaitingReceipt(t, boxHead, box, remote, 18)
		if v.Family(child) != root || v.Family(boxChild) != boxRoot || boxHead.Holder != boxChild {
			t.Fatalf("worker roots %+v and %+v, remote holder %+v", v.Family(child), v.Family(boxChild), boxHead.Holder)
		}
		if got := v.ChildWait(root); got != AnswerWait {
			t.Fatalf("parent reports descendant wait %v, want the worker's question", got)
		}
	}
}

func TestWaitingFamiliesHoldSentQuestionUntilResolution(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 6}
	root := ThreadKey{Endpoint: link.Endpoint, Thread: "root"}
	child := ThreadKey{Endpoint: link.Endpoint, Thread: "worker"}
	question := RequestKey{Thread: child, Request: "ask"}
	permission := RequestKey{Thread: root, Request: "access"}
	ask := RequestView{Key: question, Method: "item/tool/requestUserInput", Arrival: 13, Actionable: true}
	sent := ask
	sent.Answered, sent.Actionable = true, false
	corrected := ask
	corrected.Warning = &AnswerWarning{Field: "answers.q2.text", Reason: "invalid_answer", Message: "Choose a number in range"}
	next := RequestView{Key: permission, Method: "dalgona/workspace/requestPermission", Arrival: 29, Actionable: true}

	for _, step := range []struct {
		name                             string
		requests                         []RequestView
		count                            int
		key                              RequestKey
		arrival                          uint64
		answered, actionable, correction bool
	}{
		{name: "offered", requests: []RequestView{next, ask}, count: 2, key: question, arrival: 13, actionable: true},
		{name: "sent", requests: []RequestView{next, sent}, count: 2, key: question, arrival: 13, answered: true},
		{name: "correction", requests: []RequestView{next, corrected}, count: 2, key: question, arrival: 13, actionable: true, correction: true},
		{name: "resolved", requests: []RequestView{next}, count: 1, key: permission, arrival: 29, actionable: true},
	} {
		holder := waitingHolder(link, root, step.requests...)
		holder.Children = []Child{{Thread: child}}
		v := Snapshot{
			Endpoints: []EndpointView{waitingEndpoint(link)}, Threads: []*ThreadView{holder},
			Lanes: map[client.EndpointID]LaneView{link.Endpoint: {Loaded: true}},
		}.View()
		pending, families := v.PendingDecisions(), v.WaitingFamilies()
		if len(pending) != step.count || len(families) != 1 {
			t.Fatalf("%s: %d decisions and families %+v, want %d unresolved in one family", step.name, len(pending), families, step.count)
		}
		head := requireWaitingHead(t, families[0], root, root, step.count)
		for _, d := range []*Decision{head, &pending[0]} {
			requireWaitingReceipt(t, d, link, step.key, step.arrival)
			if d.Holder != root || d.Answered != step.answered || d.Actionable != step.actionable {
				t.Fatalf("%s: holder %+v, answered %t, actionable %t", step.name, d.Holder, d.Answered, d.Actionable)
			}
			if (d.Warning != nil) != step.correction {
				t.Fatalf("%s: correction warning %+v, want present %t", step.name, d.Warning, step.correction)
			}
		}
	}
}

func TestWaitingFamiliesNeverRebindAStaleLink(t *testing.T) {
	old := client.Link{Endpoint: "box", Generation: 4}
	current := client.Link{Endpoint: "box", Generation: 5}
	key := ThreadKey{Endpoint: current.Endpoint, Thread: "work"}
	request := RequestKey{Thread: key, Request: "r1"}
	view := func(link client.Link, arrival uint64) *View {
		holder := waitingHolder(link, key, RequestView{
			Key: request, Method: "item/commandExecution/requestApproval", Actionable: true, Arrival: arrival,
		})
		return Snapshot{
			Endpoints: []EndpointView{waitingEndpoint(current)}, Threads: []*ThreadView{holder},
			Lanes: map[client.EndpointID]LaneView{current.Endpoint: {Loaded: true}},
		}.View()
	}
	stale := view(old, 2)
	if len(stale.PendingDecisions()) != 0 || len(stale.WaitingFamilies()) != 0 {
		t.Fatalf("new generation exposed old sender: %+v, %+v", stale.PendingDecisions(), stale.WaitingFamilies())
	}
	fresh := view(current, 11)
	pending, families := fresh.PendingDecisions(), fresh.WaitingFamilies()
	if len(pending) != 1 || len(families) != 1 {
		t.Fatalf("current delivery yielded %d decisions and families %+v", len(pending), families)
	}
	requireWaitingReceipt(t, &pending[0], current, request, 11)
	requireWaitingReceipt(t, requireWaitingHead(t, families[0], key, key, 1), current, request, 11)
}

func TestWaitingFamiliesKeepPartialSummariesBehindRealRequests(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 3}
	listed := ThreadKey{Endpoint: link.Endpoint, Thread: "listed"}
	open := ThreadKey{Endpoint: link.Endpoint, Thread: "open"}
	request := RequestKey{Thread: open, Request: "run"}
	row := ThreadSummary{ID: listed.Thread, Status: ThreadStatus{Type: "active", Wait: ApprovalWait}}
	v := Snapshot{
		Endpoints: []EndpointView{waitingEndpoint(link)},
		Lanes: map[client.EndpointID]LaneView{
			link.Endpoint: {Loaded: true, More: true, Rows: []ThreadSummary{row, {ID: open.Thread}}},
		},
		Threads: []*ThreadView{waitingHolder(link, open, RequestView{
			Key: request, Method: "item/commandExecution/requestApproval", Arrival: 9, Actionable: true,
		})},
	}.View()
	pending, families := v.PendingDecisions(), v.WaitingFamilies()
	if !v.Incomplete() || len(pending) != 1 || len(families) != 2 {
		t.Fatalf("partial lane yielded %d decisions, families %+v, incomplete %t", len(pending), families, v.Incomplete())
	}
	requireWaitingReceipt(t, &pending[0], link, request, 9)
	requireWaitingReceipt(t, requireWaitingHead(t, families[0], open, open, 1), link, request, 9)
	if f := families[1]; f.Root != listed || f.Target != listed || f.Head != nil || f.Count != 0 {
		t.Fatalf("summary must open the listed thread without a reply or count, got %+v", f)
	}
}

func TestWaitingFamiliesExcludeOfflineSummaries(t *testing.T) {
	link := client.Link{Endpoint: "box", Generation: 3}
	row := ThreadSummary{ID: "cached", Status: ThreadStatus{Type: "active", Wait: AnswerWait}}
	offline := Snapshot{
		Endpoints: []EndpointView{{ID: link.Endpoint, Link: link, Offline: true, Phase: client.PhaseOffline}},
		Lanes:     map[client.EndpointID]LaneView{link.Endpoint: {Loaded: true, Rows: []ThreadSummary{row}}},
	}.View()
	if !offline.Incomplete() || len(offline.WaitingFamilies()) != 0 || len(offline.PendingDecisions()) != 0 {
		t.Fatalf("offline row yielded families %+v, decisions %+v, incomplete %t", offline.WaitingFamilies(), offline.PendingDecisions(), offline.Incomplete())
	}
}

func TestWaitingNeverUsesARetiredUnlistedOrCrossEndpointPresentation(t *testing.T) {
	t.Parallel()
	live := client.Link{Endpoint: "local", Generation: 8}
	old := client.Link{Endpoint: "local", Generation: 7}
	other := client.Link{Endpoint: "lab", Generation: 8}
	key := ThreadKey{Endpoint: live.Endpoint, Thread: "compile"}
	req := RequestView{
		Key: RequestKey{Thread: key, Request: "run"}, Method: "item/commandExecution/requestApproval", Arrival: 1, Actionable: true,
	}
	for _, link := range []client.Link{old, other} {
		holder := waitingHolder(link, key, req)
		holder.Thread.Status = ThreadStatus{Type: "active", Wait: ApprovalWait}
		holder.Thread.ParentThreadID = "obsolete"
		ep := waitingEndpoint(live)
		if link == other {
			ep.Link = other
		}
		v := Snapshot{
			Endpoints: []EndpointView{ep}, Threads: []*ThreadView{holder},
		}.View()
		if v.Family(key) != key || len(v.PendingDecisions()) != 0 || len(v.WaitingFamilies()) != 0 {
			t.Errorf("unlisted holder on %v projects family %v with requests %v, targets %v", link, v.Family(key), v.PendingDecisions(), v.WaitingFamilies())
		}
	}
}
