package state

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func questionBatch(t *testing.T, p *fakePort, id string) rpc.PendingRequest {
	t.Helper()
	data, err := os.ReadFile("../../../dal/tool/ask/testdata/transitions/client-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	return p.pending(id, methodQuestion, data)
}

func deliverQuestion(p *fakePort, link client.Link, pending rpc.PendingRequest) <-chan answer {
	return p.deliverRequest(link, deliveryHeader(p, link, p.next(link), "t1", pending))
}

func questionSnapshot(link client.Link, cut string, pending ...rpc.PendingRequest) answer {
	return answer{result: rpc.HistorySnapshot{
		HistoryID: "history-" + cut, Thread: rpc.Thread{ID: "t1"}, PathRevision: "path",
		StreamID: streamOf(link), CutOrdinal: cut, PendingRequests: pending,
	}}
}

type queuedQuestion struct {
	owner   *Owner
	link    client.Link
	release chan struct{}
}

func (q queuedQuestion) Notification(method string, params jsontext.Value) {
	q.owner.Notified(q.link, method, params)
}

func (q queuedQuestion) Request(ctx context.Context, method string, params jsontext.Value) (any, error) {
	select {
	case <-q.release:
		return q.owner.Requested(ctx, q.link, method, params)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *fakePort) queueQuestion(link client.Link, thread string, pending rpc.PendingRequest) chan<- struct{} {
	p.t.Helper()
	wire := newQuestionWire(p.t, p, link)
	wire.send(p, link, thread, pending)
	return wire.release
}

func TestQuestionOpeningCutCannotHideAnEarlierWireReceipt(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "overtaken")
		wire := time.Now()
		release := p.queueQuestion(link, "t1", batch)
		<-time.After(2 * time.Second)
		snapshot := time.Now()
		open <- questionSnapshot(link, "2", batch)
		before := onlyRequest(t, threadView(t, p, localThread))
		if before.Actionable || before.ReceivedAt != snapshot {
			t.Fatalf("snapshot alone: actionable=%v, received=%v; want no sender and %v", before.Actionable, before.ReceivedAt, snapshot)
		}
		<-time.After(3 * time.Second)
		close(release)
		after := onlyRequest(t, threadView(t, p, localThread))
		if !after.Actionable || after.Arrival != before.Arrival || after.ReceivedAt != wire {
			t.Fatalf("overtaken offer: actionable=%v, order=%d, age=%v; want actionable, order=%d, age=5s", after.Actionable, after.Arrival, time.Since(after.ReceivedAt), before.Arrival)
		}
	})
}

func expectWithdrawn(t *testing.T, replies <-chan answer) {
	t.Helper()
	select {
	case got := <-replies:
		if got.result != nil || !errors.Is(got.err, rpc.ErrResponded) {
			t.Fatalf("withdrawal would write a reply: result=%v, error=%v", got.result, got.err)
		}
	default:
		t.Fatal("the withdrawn request handler is still waiting")
	}
}

func expectQuestionRetained(t *testing.T, p *fakePort, before RequestView, first <-chan answer) {
	t.Helper()
	kept := onlyRequest(t, threadView(t, p, localThread))
	if !kept.Actionable || kept.Arrival != before.Arrival || kept.ReceivedAt != before.ReceivedAt {
		t.Fatal("a partial close or refresh replaced the original offer")
	}
	expectUnanswered(t, first)
}

func TestQuestionLastInterestRebasesOnlyTheReopenedSubscription(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		other := ThreadKey{Endpoint: localThread.Endpoint, Thread: "t2"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w2", Thread: other})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "same-link")
		first := deliverQuestion(p, link, batch)
		before := onlyRequest(t, threadView(t, p, localThread))
		peer := p.request(link, p.next(link), other.Thread, "peer")
		peerView := onlyRequest(t, threadView(t, p, other))
		<-time.After(3 * time.Second)
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "2", batch)
		expectQuestionRetained(t, p, before, first)
		p.owner.Submit(CloseWindow{Window: "w1"})
		synctest.Wait()
		expectWithdrawn(t, first)
		expectUnanswered(t, peer)

		<-time.After(7 * time.Second)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		now := time.Now()
		open <- questionSnapshot(link, "2", batch)
		pending := onlyRequest(t, threadView(t, p, localThread))
		if pending.Actionable || pending.ReceivedAt != now || pending.Arrival <= before.Arrival {
			t.Fatal("the reopened snapshot inherited the withdrawn sender, clock or order")
		}
		next := deliverQuestion(p, link, batch)
		replay := onlyRequest(t, threadView(t, p, localThread))
		if !replay.Actionable || replay.ReceivedAt != now || replay.Arrival != pending.Arrival {
			t.Fatal("the fresh sender did not attach to the reopened snapshot")
		}
		expectAnswer(t, next, string(submitQuestion(t, p, link, replay, "7")))
		p.owner.Submit(Answer{Link: link, Request: peerView.Key, Arrival: peerView.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, peer, `{"decision":"accept"}`)
	})
}

func TestQuestionReopeningDoesNotReuseASpentSender(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "spent")
		first := deliverQuestion(p, link, batch)
		old := onlyRequest(t, threadView(t, p, localThread))
		expectAnswer(t, first, string(submitQuestion(t, p, link, old, "31")))
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		<-time.After(10 * time.Second)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		now := time.Now()
		fresh := deliverQuestion(p, link, batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		if !r.Actionable || r.Answered || r.Warning != nil || r.ReceivedAt != now || r.Arrival <= old.Arrival {
			t.Fatal("the spent sender or its correction survived unsubscribe")
		}
		expectAnswer(t, fresh, string(submitQuestion(t, p, link, r, "8")))
		expectCorrections(t, p)
	})
}

func TestQuestionClosedDuringOpenRetiresTheUnprojectedWaiter(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "buffered")
		buffered := deliverQuestion(p, link, batch)
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		expectWithdrawn(t, buffered)
		open <- questionSnapshot(link, "1", batch)
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: batch.RequestID, Resolution: resolutionTimedOut})
		if v := settled(p); len(v.PendingDecisions()) != 0 || len(v.Notices()) != 0 {
			t.Fatal("a late snapshot or resolution revived the closed question")
		}
	})
}

func TestQuestionOldWireReceiptCannotAttachAcrossUnsubscribe(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "delayed")
		release := p.queueQuestion(link, "t1", batch)
		<-time.After(time.Second)
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		<-time.After(time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		now := time.Now()
		open <- questionSnapshot(link, "1", batch)
		synctest.Wait()
		close(release)
		pending := onlyRequest(t, threadView(t, p, localThread))
		if pending.Actionable || pending.ReceivedAt != now {
			t.Fatal("a delayed callback from before unsubscribe claimed the new snapshot")
		}
		fresh := deliverQuestion(p, link, batch)
		expectAnswer(t, fresh, string(submitQuestion(t, p, link, pending, "7")))
	})
}

func TestQuestionDeliveryPredatingTheChildViewStillBelongsToItsParent(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: localThread.Endpoint, Thread: "parent"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: localThread.Thread})
		batch := questionBatch(t, p, "parent-clock")
		wire := time.Now()
		release := p.queueQuestion(link, localThread.Thread, batch)
		<-time.After(2 * time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "2", batch)
		synctest.Wait()
		close(release)
		r := onlyRequest(t, threadView(t, p, localThread))
		if !r.Actionable || r.ReceivedAt != wire {
			t.Fatal("opening a second route discarded the active parent's earlier delivery")
		}
		p.owner.Submit(CloseWindow{Window: "child"})
		synctest.Wait()
		next := deliverQuestion(p, link, batch)
		fresh := onlyRequest(t, threadView(t, p, parent))
		if !fresh.ReceivedAt.After(wire) || fresh.Arrival == r.Arrival {
			t.Fatal("an explicit child unsubscribe left the original source delivery active")
		}
		expectAnswer(t, next, string(submitQuestion(t, p, link, fresh, "7")))
	})
}

func TestOpeningWindowReleasesUnclaimedDeliveriesAtItsCut(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "parent", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		unclaimed := p.request(link, p.next(link), "other", "unclaimed")
		expectUnanswered(t, unclaimed)
		open <- questionSnapshot(link, "1")
		synctest.Wait()
		expectWithdrawn(t, unclaimed)
	})
}

func TestChildRequestDuringParentOpenFollowsItsQueuedSpawn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "keep", Thread: ThreadKey{Endpoint: "local", Thread: "other"}})
		synctest.Wait()
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "parent", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: "child"})
		replies := p.request(link, p.next(link), "child", "early")
		expectUnanswered(t, replies)
		open <- questionSnapshot(link, "0")
		r := onlyRequest(t, threadView(t, p, localThread))
		if r.Key.Thread.Thread != "child" || !r.Actionable {
			t.Fatal("the opening parent lost its child's request")
		}
		p.owner.Submit(CloseWindow{Window: "parent"})
		synctest.Wait()
		expectUnanswered(t, replies)
		p.owner.Submit(OpenView{Window: "child", Thread: r.Key.Thread})
		synctest.Wait()
		open <- answer{result: rpc.HistorySnapshot{
			HistoryID: "child", Thread: rpc.Thread{ID: r.Key.Thread.Thread}, PathRevision: "path",
			StreamID: streamOf(link), CutOrdinal: "2", PendingRequests: []rpc.PendingRequest{
				{RequestID: r.Key.Request, Method: r.Method, Details: rpc.ContentSummary{Total: r.Details.Total, Digest: r.Details.Digest}},
			},
		}}
		child := onlyRequest(t, threadView(t, p, r.Key.Thread))
		if child.Key != r.Key || child.Arrival != r.Arrival || !child.Actionable || p.link("local") != link {
			t.Fatal("a child snapshot without redelivery lost the original offer")
		}
		p.owner.Submit(Answer{Link: link, Request: child.Key, Arrival: child.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replies, `{"decision":"accept"}`)
	})
}

func TestQuestionUnsubscribeCancelsTheObsoleteDetailsRead(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		stopped := make(chan error, 1)
		p.handle(methodDetails, func(ctx context.Context, _ portCall) (any, error) {
			<-ctx.Done()
			stopped <- ctx.Err()
			return nil, ctx.Err()
		})
		waiter := deliverQuestion(p, p.link("local"), questionBatch(t, p, "reading"))
		now := time.Now()
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		synctest.Wait()
		expectCancelledAt(t, stopped, now)
		expectWithdrawn(t, waiter)
	})
}

func TestChildRequestSurvivesClosingItsPresentingParent(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		child := ThreadKey{Endpoint: localThread.Endpoint, Thread: "child"}
		p.owner.Submit(OpenView{Window: "parent", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: child.Thread})
		replies := p.request(link, p.next(link), child.Thread, "held")
		before := onlyRequest(t, threadView(t, p, localThread))
		p.owner.Submit(OpenView{Window: "child", Thread: child})
		synctest.Wait()
		p.owner.Submit(CloseWindow{Window: "parent"})
		r := onlyRequest(t, threadView(t, p, child))
		if r.Key.Thread != child || r.Key != before.Key || !r.Actionable || r.Arrival != before.Arrival {
			t.Fatal("closing the presenting parent lost the pending child's sender, identity or order")
		}
		p.owner.Submit(Answer{Link: link, Request: r.Key, Arrival: r.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replies, `{"decision":"accept"}`)
		p.event(link, child.Thread, methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: child.Thread, RequestID: r.Key.Request, Resolution: resolutionAnswered})
		if len(settled(p).PendingDecisions()) != 0 {
			t.Fatal("the child's resolution left its transferred card open")
		}
	})
}

func TestChildUnsubscribeWithdrawsItsOfferFromTheParent(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		child := ThreadKey{Endpoint: localThread.Endpoint, Thread: "child"}
		p.owner.Submit(OpenView{Window: "parent", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: "t1", ChildID: child.Thread})
		held := p.request(link, p.next(link), child.Thread, "withdrawn")
		p.owner.Submit(OpenView{Window: "child", Thread: child})
		synctest.Wait()
		direct := p.request(link, p.next(link), child.Thread, "direct")
		p.owner.Submit(CloseWindow{Window: "child"})
		if len(threadView(t, p, localThread).Requests) != 0 {
			t.Fatal("the parent retained a request withdrawn by source thread")
		}
		expectWithdrawn(t, held)
		expectWithdrawn(t, direct)
		replay := p.request(link, p.next(link), child.Thread, "withdrawn")
		r := onlyRequest(t, threadView(t, p, localThread))
		p.owner.Submit(Answer{Link: link, Request: r.Key, Arrival: r.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, replay, `{"decision":"accept"}`)
		p.event(link, child.Thread, methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: child.Thread, RequestID: r.Key.Request, Resolution: resolutionAnswered})
		if len(settled(p).PendingDecisions()) != 0 {
			t.Fatal("the parent retained the resolved child replay")
		}
	})
}

func TestQuestionReplayKeepsTheFirstReceiptOnTheNewLink(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		batch := questionBatch(t, p, "replay-clock")
		wire := time.Now()
		release := p.queueQuestion(p.link("local"), "t1", batch)
		<-time.After(3 * time.Second)
		close(release)
		first := onlyRequest(t, threadView(t, p, localThread))
		if !first.Actionable || first.ReceivedAt != wire {
			t.Fatalf("live offer: actionable=%v, age=%v; want actionable, age=3s", first.Actionable, time.Since(first.ReceivedAt))
		}
		p.lose("local", client.PhaseOffline)
		if len(threadView(t, p, localThread).Requests) != 0 {
			t.Fatal("lost link retained a live question")
		}
		<-time.After(10 * time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Connect{Endpoint: "local"})
		synctest.Wait()
		link := p.link("local")
		snapshot := time.Now()
		open <- questionSnapshot(link, "1", batch)
		synctest.Wait()
		<-time.After(2 * time.Second)
		deliverQuestion(p, link, batch)
		replay := onlyRequest(t, threadView(t, p, localThread))
		if !replay.Actionable || replay.Arrival != first.Arrival || replay.ReceivedAt != snapshot {
			t.Fatalf("replay: actionable=%v, order=%d, age=%v; want actionable, order=%d, age=2s", replay.Actionable, replay.Arrival, time.Since(replay.ReceivedAt), first.Arrival)
		}
	})
}

func TestQuestionReceiptIgnoresLostAndForeignSenders(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		batch := questionBatch(t, p, "collision")
		lost := p.queueQuestion(p.link("local"), "t1", batch)
		p.lose("local", client.PhaseOffline)
		synctest.Wait()
		<-time.After(4 * time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Connect{Endpoint: "local"})
		synctest.Wait()
		link := p.link("local")
		foreign := p.queueQuestion(link, "t2", batch)
		<-time.After(2 * time.Second)
		snapshot := time.Now()
		open <- questionSnapshot(link, "1", batch)
		synctest.Wait()
		for _, release := range []chan<- struct{}{lost, foreign} {
			close(release)
			tv := threadView(t, p, localThread)
			r := onlyRequest(t, tv)
			if tv.Link != link || r.Actionable || r.ReceivedAt != snapshot {
				t.Fatalf("unrelated sender changed link to %v, actionable=%v, receipt=%v; want %v, false, %v", tv.Link, r.Actionable, r.ReceivedAt, link, snapshot)
			}
		}
	})
}

func TestQuestionReceiptPrecedesTheSnapshotCutAndQueueDelay(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		first, second := questionBatch(t, p, "a"), questionBatch(t, p, "b")
		started := time.Now()
		a := deliverQuestion(p, link, first)
		<-time.After(time.Second)
		b := deliverQuestion(p, link, second)
		<-time.After(2 * time.Second)
		open <- questionSnapshot(link, "1", first)
		requests := threadView(t, p, localThread).Requests
		if len(requests) != 2 || requests[0].Key.Request != "a" || requests[1].Key.Request != "b" || requests[0].Arrival >= requests[1].Arrival {
			t.Fatal("the snapshot and the queued offer did not retain delivery order")
		}
		if requests[0].ReceivedAt != started || requests[1].ReceivedAt != started.Add(time.Second) {
			t.Fatalf("ages at first display = %v, %v; want 3s, 2s", time.Since(requests[0].ReceivedAt), time.Since(requests[1].ReceivedAt))
		}
		<-time.After(5 * time.Minute)
		expectUnanswered(t, a)
		expectUnanswered(t, b)
		if len(threadView(t, p, localThread).Requests) != 2 {
			t.Fatal("a local timer closed an unresolved question")
		}
	})
}

func TestQuestionRefreshWhileReadingRetainsTheFirstPendingReceipt(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		open := holdSandboxReply(p, methodOpen)
		ready := make(chan struct{})
		p.handle(methodDetails, func(ctx context.Context, call portCall) (any, error) {
			select {
			case <-ready:
				return p.standard(ctx, call)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "pending")
		received := time.Now()
		open <- questionSnapshot(link, "1", batch)
		synctest.Wait()
		<-time.After(2 * time.Second)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "1", batch)
		synctest.Wait()
		close(ready)
		r := onlyRequest(t, threadView(t, p, localThread))
		if r.ReceivedAt != received || r.Actionable {
			t.Fatalf("refresh while loading left receipt age %v and actionable=%v; want 2s and no sender", time.Since(r.ReceivedAt), r.Actionable)
		}
	})
}

func submitQuestion(t *testing.T, p *fakePort, link client.Link, r RequestView, days string) jsontext.Value {
	t.Helper()
	result, err := rpc.Marshal(rpc.StructuredAnswers{"q1": {}, "q2": {Text: days}, "q3": {}})
	if err != nil {
		t.Fatal(err)
	}
	p.owner.Submit(Answer{Link: link, Request: r.Key, Arrival: r.Arrival, Result: result})
	return result
}

func questionWarning(id, thread string) rpc.WarningNotification {
	return rpc.WarningNotification{RequestID: id, ThreadID: thread, Field: "answers.q2.text", Reason: "invalid_answer", Message: "Choose a number in range"}
}

func expectQuestionSent(t *testing.T, p *fakePort, key ThreadKey, received time.Time) {
	t.Helper()
	r := onlyRequest(t, threadView(t, p, key))
	if !r.Answered || r.Actionable || r.Warning != nil || r.ReceivedAt != received {
		t.Fatalf("question on %v changed while awaiting resolution: sent=%v actionable=%v warning=%v received=%v", key, r.Answered, r.Actionable, r.Warning != nil, r.ReceivedAt)
	}
}

func TestQuestionCorrectionPreservesTheSentWindowAndReceiptAcrossRefresh(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		box := ThreadKey{Endpoint: "box", Thread: "t1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w2", Thread: box})
		synctest.Wait()
		link, other := p.link("local"), p.link("box")
		batch := questionBatch(t, p, "shared")
		received := time.Now()
		first := deliverQuestion(p, link, batch)
		peer := deliverQuestion(p, other, batch)
		warning := questionWarning(batch.RequestID, "t1")
		p.event(link, "t1", "warning", warning)
		initial := onlyRequest(t, threadView(t, p, localThread))
		if initial.Warning != nil {
			t.Fatal("an unsolicited warning reached an unsent question")
		}
		expectAnswer(t, first, string(submitQuestion(t, p, link, initial, "31")))
		p.event(other, "t1", "warning", warning)
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "unrelated"))
		p.event(link, "t1", "warning", questionWarning("unrelated", "t1"))
		expectQuestionSent(t, p, localThread, received)
		<-time.After(3 * time.Second)
		p.event(link, "t1", "warning", warning)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "5", batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		if r.Answered || !r.Actionable || r.Warning == nil || r.Warning.Field != warning.Field || r.ReceivedAt != received {
			t.Fatal("a matching correction did not survive refresh with its field and original clock")
		}
		corrected := submitQuestion(t, p, link, r, "7")
		submitQuestion(t, p, link, r, "8")
		expectQuestionSent(t, p, localThread, received)
		expectCorrections(t, p, batch.RequestID+" "+string(corrected))
		if r := onlyRequest(t, threadView(t, p, box)); !r.Actionable || r.Warning != nil {
			t.Fatal("the other endpoint's window inherited the correction")
		}
		expectUnanswered(t, peer)
	})
}

func TestParkedChildReceivesCorrection(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		keep := ThreadKey{Endpoint: "local", Thread: "other"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		p.owner.Submit(OpenView{Window: "keep", Thread: keep})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		batch := questionBatch(t, p, "parked-child")
		wire := newQuestionWire(t, p, link)
		close(wire.release)
		received := time.Now()
		wire.send(p, link, "t1", batch)
		before := onlyRequest(t, threadView(t, p, parent))
		if before.Key != (RequestKey{Thread: localThread, Request: batch.RequestID}) || !before.Actionable {
			t.Fatalf("parent did not offer the child's question: %v, actionable=%v", before.Key, before.Actionable)
		}
		wire.expect(t, batch.RequestID, submitQuestion(t, p, link, before, "31"))
		expectQuestionSent(t, p, parent, received)

		p.owner.Submit(CloseWindow{Window: "parent"})
		if len(threadView(t, p, keep).Requests) != 0 {
			t.Fatal("the unrelated view adopted the child's question")
		}
		<-time.After(time.Second)
		other := questionWarning("unrelated", "t1")
		other.Field = "answers.q1.note"
		p.event(link, "t1", "warning", other)
		warning := questionWarning(batch.RequestID, "t1")
		p.event(link, "t1", "warning", warning)
		synctest.Wait()

		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "4", batch)
		child := onlyRequest(t, threadView(t, p, localThread))
		expectSameQuestion(t, child, before)
		if child.Answered || !child.Actionable || child.Warning == nil || child.Warning.Field != warning.Field {
			t.Fatalf("parked child did not reopen for %s: sent=%v actionable=%v warning=%+v", warning.Field, child.Answered, child.Actionable, child.Warning)
		}
		expectCorrections(t, p)
		corrected := submitQuestion(t, p, link, child, "7")
		expectQuestionSent(t, p, localThread, received)
		expectCorrections(t, p, batch.RequestID+" "+string(corrected))
		if got := p.calls(methodRespond)[0].link; got != link {
			t.Fatalf("correction used %v, want original link %v", got, link)
		}
	})
}

func TestQuestionResolutionDoesNotAttributeTheWinningWindow(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w2", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "race")
		replies := deliverQuestion(p, link, batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		expectAnswer(t, replies, string(submitQuestion(t, p, link, r, "7")))
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		expectQuestionSent(t, p, localThread, r.ReceivedAt)
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: batch.RequestID, Resolution: resolutionAnswered})
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		tv := threadView(t, p, localThread)
		if len(tv.Requests) != 0 || len(tv.Resolved) != 1 || tv.Resolved[0].AnsweredHere || tv.Resolved[0].Resolution != resolutionAnswered {
			t.Fatal("the resolution reopened the card or credited the local submission")
		}
		holdSandboxReply(p, methodDetails)
		early := deliverQuestion(p, link, questionBatch(t, p, "reading"))
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: "reading", Resolution: resolutionAnswered})
		expectRefusedReplies(t, early)
		for _, notice := range settled(p).Notices() {
			if strings.Contains(strings.ToLower(notice.Text), "another client") {
				t.Fatal("the resolution identified a remote winner")
			}
		}
	})
}

func TestQuestionResolutionRequiresVerifiedCallDetails(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		verified := questionBatch(t, p, "verified")
		corrupt := questionBatch(t, p, "corrupt")
		corrupt.Details.Digest = strings.Repeat("0", 64)
		first := deliverQuestion(p, link, verified)
		bad := deliverQuestion(p, link, corrupt)
		holdSandboxReply(p, methodDetails)
		loading := deliverQuestion(p, link, questionBatch(t, p, "loading"))
		for _, id := range []string{"verified", "corrupt", "loading"} {
			p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: id, Resolution: resolutionTimedOut})
		}
		expectRefusedReplies(t, first, bad, loading)
		got := threadView(t, p, localThread).Resolved
		want := ResolvedRequest{Key: RequestKey{Thread: localThread, Request: verified.RequestID}, Method: methodQuestion, Turn: "turn-1", Item: "ask-batch", QuestionCount: 3, Resolution: resolutionTimedOut}
		if len(got) != 3 || got[0] != want {
			t.Fatalf("verified question resolution lost its call identity or count: %+v", got)
		}
		for _, note := range got[1:] {
			if note.Turn != "" || note.Item != "" || note.QuestionCount != 0 {
				t.Fatalf("unverified request identified a transcript call: %+v", note)
			}
		}
	})
}

func TestQuestionTransportErrorIsNotACorrection(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "write")
		first := deliverQuestion(p, link, batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		expectAnswer(t, first, string(submitQuestion(t, p, link, r, "31")))
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		p.handle(methodRespond, func(context.Context, portCall) (any, error) { return nil, errors.New("private answer payload") })
		submitQuestion(t, p, link, r, "7")
		expectQuestionSent(t, p, localThread, r.ReceivedAt)
		notices := settled(p).Notices()
		if len(notices) != 1 || strings.Contains(notices[0].Text, "private answer payload") {
			t.Fatal("correction write failure was hidden or exposed its payload")
		}
	})
}

func delayedCorrectionFailure(t *testing.T, p *fakePort) chan<- struct{} {
	release := make(chan struct{})
	p.handle(methodRespond, func(ctx context.Context, _ portCall) (any, error) {
		<-ctx.Done()
		select {
		case <-release:
		case <-t.Context().Done():
		}
		return nil, ctx.Err()
	})
	return release
}

func TestQuestionRejoinRebasesTheClockAndRejectsPreviousGenerationCorrections(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		old := p.link("local")
		batch := questionBatch(t, p, "same-id")
		first := deliverQuestion(p, old, batch)
		before := onlyRequest(t, threadView(t, p, localThread))
		expectAnswer(t, first, string(submitQuestion(t, p, old, before, "31")))
		p.event(old, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		release := delayedCorrectionFailure(t, p)
		submitQuestion(t, p, old, before, "7")
		synctest.Wait()
		p.lose("local", client.PhaseOffline)
		if len(threadView(t, p, localThread).Requests) != 0 {
			t.Fatal("the disconnected view retained a private question")
		}
		<-time.After(20 * time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Connect{Endpoint: "local"})
		synctest.Wait()
		link := p.link("local")
		rejoined := time.Now()
		open <- questionSnapshot(link, "1", batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		if r.ReceivedAt != rejoined || r.Arrival != before.Arrival || r.Actionable || r.Answered || r.Warning != nil {
			t.Fatal("a same-ID snapshot did not retain order with a fresh clock and no previous sender")
		}
		<-time.After(time.Second)
		next := deliverQuestion(p, link, batch)
		expectAnswer(t, next, string(submitQuestion(t, p, link, r, "8")))
		p.event(old, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		close(release)
		expectQuestionSent(t, p, localThread, rejoined)
		if len(settled(p).Notices()) != 0 {
			t.Fatal("the retired connection reported a failure on the new question")
		}
	})
}

func TestQuestionDelayedAnswerCannotClaimAReplayedRequest(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		batch := questionBatch(t, p, "replay")
		original := deliverQuestion(p, p.link("local"), batch)
		frame := threadView(t, p, localThread)
		before := onlyRequest(t, frame)
		p.lose("local", client.PhaseOffline)
		synctest.Wait()
		expectRefusedReplies(t, original)
		p.owner.Submit(Connect{Endpoint: "local"})
		synctest.Wait()
		link := p.link("local")
		replay := deliverQuestion(p, link, batch)
		var r RequestView
		for _, stale := range []client.Link{frame.Link, {}, {Endpoint: "box", Generation: link.Generation}} {
			submitQuestion(t, p, stale, before, "3")
			r = onlyRequest(t, threadView(t, p, localThread))
			if !r.Actionable || r.Answered {
				t.Fatalf("a reply from %v consumed the replay on %v", stale, link)
			}
			expectUnanswered(t, replay)
		}
		expectAnswer(t, replay, string(submitQuestion(t, p, link, r, "7")))
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		submitQuestion(t, p, frame.Link, before, "5")
		r = onlyRequest(t, threadView(t, p, localThread))
		if !r.Actionable || r.Warning == nil {
			t.Fatal("the old frame consumed the new connection's correction")
		}
		expectCorrections(t, p)
	})
}

func TestHostQuestionKeepsItsUndatedLegacyReply(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		data, err := rpc.Marshal(rpc.ToolRequestUserInputParams{ThreadID: "t1", IsBlocking: true, Questions: []rpc.ToolRequestUserInputQuestion{
			{ID: "q1", Header: "Database", Question: "Which database?"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		link := p.link("local")
		out := deliverQuestion(p, link, p.pending("host", methodQuestion, data))
		r := onlyRequest(t, threadView(t, p, localThread))
		if !r.ReceivedAt.IsZero() || !r.Actionable {
			t.Fatal("an undated host question acquired a model deadline or lost its response sender")
		}
		p.owner.Submit(Answer{Link: link, Request: r.Key, Arrival: r.Arrival, Result: jsontext.Value(goodAnswer)})
		expectAnswer(t, out, goodAnswer)
	})
}
