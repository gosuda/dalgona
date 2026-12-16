package state

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func expectPublishedCapabilities(t *testing.T, v *View, id client.EndpointID, want [4]bool, sandbox SandboxFacts) {
	t.Helper()
	ep, ok := v.Endpoint(id)
	if !ok || !ep.Live {
		t.Fatalf("no live endpoint %s", id)
	}
	c := ep.Capabilities
	got := [4]bool{c.Offers(rpc.FeatureWorkspace), c.Offers(rpc.FeatureTerminal), c.Records(methodTurnStart), c.Records(methodTurnSteer)}
	if got != want {
		t.Errorf("%s workspace, terminal, start receipt, steer receipt = %v, want %v", id, got, want)
	}
	if c.Sandbox != sandbox {
		t.Errorf("%s sandbox %+v, want %+v", id, c.Sandbox, sandbox)
	}
}

func TestPublishedCapabilitiesSurviveTransportReuse(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.mu.Lock()
		p.caps.Features = map[string]int{rpc.FeatureWorkspace: 2, rpc.FeatureTerminal: 0}
		p.caps.ReceiptMethods = []string{methodTurnStart}
		p.caps.Sandbox = &rpc.SandboxCapabilities{Backend: "landlock", Available: true, OuterSandbox: true, OuterSandboxReason: "container"}
		p.mu.Unlock()
		p.owner.Submit(Connect{Endpoint: "local"})
		first := settled(p)

		p.mu.Lock()
		p.caps.Features[rpc.FeatureWorkspace], p.caps.Features[rpc.FeatureTerminal] = 0, 1
		p.caps.ReceiptMethods[0] = methodTurnSteer
		*p.caps.Sandbox = rpc.SandboxCapabilities{Backend: "seatbelt", UnavailableCause: "disabled"}
		p.mu.Unlock()
		p.owner.Submit(Connect{Endpoint: "box"})
		both := settled(p)

		for _, v := range []*View{first, both} {
			expectPublishedCapabilities(t, v, "local", [4]bool{true, false, true, false}, SandboxFacts{Reported: true, Backend: "landlock", Available: true, OuterSandbox: true, OuterSandboxReason: "container"})
		}
		expectPublishedCapabilities(t, both, "box", [4]bool{false, true, false, true}, SandboxFacts{Reported: true, Backend: "seatbelt", UnavailableCause: "disabled"})
	})
}

func displayPage(_ context.Context, call portCall) (any, error) {
	if call.params.(rpc.ThreadListParams).Cursor == "older" {
		return rpc.ThreadListResponse{Data: []rpc.Thread{row("old", 10)}}, nil
	}
	first := row("t1", 20)
	first.Name, first.Preview = "Design", "A sketch"
	first.Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnUserInput"}}
	return rpc.ThreadListResponse{Data: []rpc.Thread{first}, NextCursor: "older"}, nil
}

func expectPublishedRows(t *testing.T, v *View, want ...ThreadSummary) {
	t.Helper()
	if got := v.Lane("local").Rows; !slices.Equal(got, want) {
		t.Errorf("lane %+v, want %+v", got, want)
	}
	if got := v.Navigation("local"); !slices.Equal(got, want) {
		t.Errorf("navigation %+v, want %+v", got, want)
	}
	for _, row := range want {
		if got, ok := v.Summary(ThreadKey{Endpoint: "local", Thread: row.ID}); !ok || got != row {
			t.Errorf("listed summary %+v (present %v), want %+v", got, ok, row)
		}
	}
}

func TestPublishedSummarySurvivesPagingRenameAndArchive(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodThreadList, displayPage)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		first := settled(p)
		p.owner.Submit(LoadThreads{Endpoint: "local"})
		paged := settled(p)
		link := p.link("local")
		rename(p, link, "Revised")
		p.event(link, "t1", methodStatus, rpc.ThreadStatusChangedNotification{ThreadID: "t1", Seq: 1, Status: rpc.ThreadStatus{Type: "idle"}})
		edited := settled(p)
		p.event(link, "t1", "thread/archived", rpc.ThreadArchivedNotification{ThreadID: "t1"})
		archived := settled(p)

		original := ThreadSummary{ID: "t1", Name: "Design", Preview: "A sketch", UpdatedAt: 20, Status: ThreadStatus{Type: "active", Wait: AnswerWait}}
		old := ThreadSummary{ID: "old", UpdatedAt: 10}
		revised := original
		revised.Name, revised.Status = "Revised", ThreadStatus{Type: "idle"}
		expectPublishedRows(t, first, original)
		expectPublishedRows(t, paged, original, old)
		expectPublishedRows(t, edited, revised, old)
		expectPublishedRows(t, archived, old)
		if _, ok := first.Summary(ThreadKey{Endpoint: "local", Thread: "old"}); ok {
			t.Error("later page leaked into first summary index")
		}
		if _, ok := archived.Summary(localThread); ok {
			t.Error("archived thread still listed")
		}
	})
}

func TestLaneReconciliationRetriesTheCheckedPageWithoutRewritingPublishedRows(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		page := holdSandboxReply(p, methodThreadList)
		load := LoadThreads{Endpoint: "local"}
		deliver := func(next string, rows ...rpc.Thread) *View {
			page <- answer{result: rpc.ThreadListResponse{Data: rows, NextCursor: next}}
			return settled(p)
		}
		p.owner.Submit(load)
		deliver("second", row("a", 30))
		p.owner.Submit(load)
		before := deliver("third", row("b", 20))
		p.owner.Submit(load)
		deliver("", row("c", 10))
		deliver("recheck", row("d", 40))
		page <- answer{err: errors.New("connection paused")}
		failed := settled(p)
		expectLane(t, failed.Lane("local"), []string{"d/", "a/", "b/", "c/"}, true)
		p.owner.Submit(load)
		revised := row("a", 35)
		revised.Name, revised.Preview, revised.Model = "Design", "Edited", "model"
		revised.Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
		current := deliver("third", revised)
		expectLane(t, before.Lane("local"), []string{"a/", "b/"}, false)
		expectLane(t, failed.Lane("local"), []string{"d/", "a/", "b/", "c/"}, true)
		expectLane(t, current.Lane("local"), []string{"d/", "a/Design", "b/", "c/"}, false)
		summary, ok := current.Summary(ThreadKey{Endpoint: "local", Thread: "a"})
		if !ok {
			t.Fatalf("missing current summary for thread a, want model %q, preview %q, updated %d, wait %v", "model", "Edited", 35, ApprovalWait)
		}
		if summary.Model != "model" || summary.Preview != "Edited" || summary.UpdatedAt != 35 || summary.Status.Wait != ApprovalWait {
			t.Fatalf("current summary %+v, want model %q, preview %q, updated %d, wait %v", summary, "model", "Edited", 35, ApprovalWait)
		}
		if got := listCursors(p); !slices.Equal(got, []string{"", "second", "third", "", "recheck", "recheck"}) {
			t.Fatalf("list cursors %q, want %q", got, []string{"", "second", "third", "", "recheck", "recheck"})
		}
	})
}

func inspectPublishedFrame(v *View, source string) error {
	thread, ok := v.Thread(localThread)
	rows := v.Navigation("local")
	switch {
	case !ok || len(thread.Turns) != 1 || len(thread.Turns[0].Items) != 1:
		return errors.New("missing transcript item")
	case string(thread.Turns[0].Items[0].Tail) != source:
		return errors.New("transcript source changed during inspection")
	case len(rows) != 1 || rows[0].Title() != "Design":
		return errors.New("missing Design in navigation")
	case len(v.PendingDecisions()) != 1 || len(v.WaitingFamilies()) != 1:
		return errors.New("missing pending approval or its family")
	}
	return nil
}

func TestPublishedDisplayReadsReuseTranscriptWithoutRPC(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodThreadList, displayPage)
		const source = "# Design\n\nA paragraph with **emphasis** and `code`."
		openStreaming(p, localThread, source)
		link := p.link("local")
		replies := p.request(link, p.next(link), "t1", "approval")
		v := settled(p)
		callCount := func() int {
			p.mu.Lock()
			defer p.mu.Unlock()
			return len(p.log)
		}
		before := callCount()
		allocs := testing.AllocsPerRun(100, func() {
			if err := inspectPublishedFrame(v, source); err != nil {
				t.Fatal(err)
			}
		})
		synctest.Wait()
		if after := callCount(); after != before {
			t.Errorf("display inspection issued %d extra RPCs", after-before)
		}
		if allocs != 0 {
			t.Errorf("display inspection allocated %v times per read, want zero", allocs)
		}
		expectUnanswered(t, replies)
	})
}
