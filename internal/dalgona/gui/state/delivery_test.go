package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestReopenedQuestionRejectsEarlierViewActions(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "keep", Thread: ThreadKey{Endpoint: "local", Thread: "t2"}})
		open := OpenView{Window: "reader", Thread: localThread}
		p.owner.Submit(open)
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "returned")
		first := deliverQuestion(p, link, batch)
		previous := onlyRequest(t, threadView(t, p, localThread))
		result := jsontext.Value(`{"answers":{"q1":{},"q2":{"text":"31"},"q3":{}}}`)
		answer := Answer{Link: link, Request: previous.Key, Arrival: previous.Arrival, Result: result}
		p.owner.Submit(answer)
		expectAnswer(t, first, string(result))
		p.event(link, "t1", "warning", questionWarning(batch.RequestID, "t1"))
		release := make(chan struct{})
		p.handle(methodRespond, func(ctx context.Context, _ portCall) (any, error) {
			select {
			case <-release:
				return nil, errors.New("first delivery ended")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		answer.Result = jsontext.Value(`{"answers":{"q1":{},"q2":{"text":"7"},"q3":{}}}`)
		p.owner.Submit(answer)
		synctest.Wait()
		expectCorrections(t, p, batch.RequestID+" "+string(answer.Result))
		p.owner.Submit(CloseView(open))
		synctest.Wait()
		p.owner.Submit(open)
		synctest.Wait()
		second := deliverQuestion(p, link, batch)
		current := onlyRequest(t, threadView(t, p, localThread))
		if !current.Actionable || current.Key != previous.Key || p.link("local") != link {
			t.Fatalf("the reopened view did not get the same question on the same link: %+v", current)
		}
		p.owner.Submit(answer)
		if !onlyRequest(t, threadView(t, p, localThread)).Actionable {
			t.Fatal("input from a closed view consumed a later delivery")
		}
		expectUnanswered(t, second)
		answer.Arrival = current.Arrival
		p.owner.Submit(answer)
		expectAnswer(t, second, string(answer.Result))
		notices := len(settled(p).Notices())
		close(release)
		expectQuestionSent(t, p, localThread, current.ReceivedAt)
		if len(settled(p).Notices()) != notices {
			t.Fatal("a retired correction reported its failure against the current delivery")
		}
	})
}

type questionWire struct {
	server  net.Conn
	conn    *rpc.Conn
	release chan struct{}
}

func newQuestionWire(t *testing.T, p *fakePort, link client.Link) questionWire {
	t.Helper()
	server, peer := net.Pipe()
	q := queuedQuestion{owner: p.owner, link: link, release: make(chan struct{}, 1)}
	conn := rpc.Dial(rpc.WithOrderedRequests(t.Context()), peer, q)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = server.Close()
	})
	return questionWire{server: server, conn: conn, release: q.release}
}

func (w questionWire) send(p *fakePort, link client.Link, thread string, pending rpc.PendingRequest) {
	p.t.Helper()
	if err := w.server.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		p.t.Fatal(err)
	}
	params := deliveryHeader(p, link, p.next(link), thread, pending)
	frame := mustJSON(p.t, map[string]any{"jsonrpc": "2.0", "id": pending.RequestID, "method": rpc.MethodRequest, "params": params})
	if _, err := w.server.Write(append(frame, '\n')); err != nil {
		p.t.Fatal(err)
	}
	synctest.Wait()
}

type replyFrame struct {
	ID     string         `json:"id"`
	Method string         `json:"method"`
	Result jsontext.Value `json:"result"`
	Error  jsontext.Value `json:"error"`
}

func (w questionWire) expect(t *testing.T, id string, want jsontext.Value) {
	t.Helper()
	synctest.Wait()
	if err := w.conn.Notify("boundary", nil); err != nil {
		t.Fatal(err)
	}
	if err := w.server.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(w.server)
	if id != "" {
		got := readReplyFrame(t, reader)
		if got.ID != id || got.Error != nil || !bytes.Equal(got.Result, want) {
			t.Fatalf("on-wire response was %+v, want only %q: %s", got, id, want)
		}
	}
	if got := readReplyFrame(t, reader); got.Method != "boundary" {
		t.Fatalf("unexpected response before boundary: %+v", got)
	}
}

func readReplyFrame(t *testing.T, reader *bufio.Reader) replyFrame {
	t.Helper()
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode[replyFrame](line)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOrderedRedeliverySendsOneAnswerAcrossCallbackCancellation(t *testing.T) {
	for _, when := range []string{"before", "during", "after"} {
		t.Run(when, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				checkRedelivery(t, p, when)
			})
		})
	}
}

func checkRedelivery(t *testing.T, p *fakePort, when string) {
	p.owner.Submit(OpenView{Window: "reader", Thread: localThread})
	synctest.Wait()
	link := p.link("local")
	wire := newQuestionWire(t, p, link)
	batch := questionBatch(t, p, "redelivered")
	wire.release <- struct{}{}
	wire.send(p, link, "t1", batch)
	before := onlyRequest(t, threadView(t, p, localThread))
	if !before.Actionable {
		t.Fatal("initial callback was not available")
	}
	<-time.After(time.Second)
	var result jsontext.Value
	if when == "before" {
		result = submitQuestion(t, p, link, before, "7")
		synctest.Wait()
	}
	if when != "during" {
		close(wire.release)
	}
	wire.send(p, link, "t1", batch)
	current := onlyRequest(t, threadView(t, p, localThread))
	expectSameQuestion(t, current, before)
	switch when {
	case "during":
		result = submitQuestion(t, p, link, before, "7")
		synctest.Wait()
		wire.expect(t, "", nil)
		close(wire.release)
	case "after":
		if !current.Actionable {
			t.Fatal("a canceled callback disabled its replacement")
		}
		result = submitQuestion(t, p, link, current, "7")
	}
	expectQuestionSent(t, p, localThread, before.ReceivedAt)
	wire.expect(t, batch.RequestID, result)
	expectCorrections(t, p)
}

func expectSameQuestion(t *testing.T, current, before RequestView) {
	t.Helper()
	if len(current.Params) == 0 || current.Key != before.Key || current.Arrival != before.Arrival || current.ReceivedAt != before.ReceivedAt || !bytes.Equal(current.Params, before.Params) {
		t.Fatal("redelivery replaced the active question, receipt or draft identity")
	}
}

func TestOrderedResolutionDoesNotWriteARefusal(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "reader", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		wire := newQuestionWire(t, p, link)
		close(wire.release)
		batch := questionBatch(t, p, "resolved")
		wire.send(p, link, "t1", batch)
		wire.send(p, link, "t1", batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		ordinal := rpc.FormatDecimal(p.next(link))
		event := rpc.EventParams{
			StreamID: streamOf(link), FirstOrdinal: ordinal, LastOrdinal: ordinal, ThreadID: "t1", Method: methodResolved,
			Params: mustJSON(t, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: batch.RequestID, Resolution: resolutionTimedOut}),
		}
		frame := mustJSON(t, map[string]any{"jsonrpc": "2.0", "method": rpc.MethodEvent, "params": event})
		if _, err := wire.server.Write(append(frame, '\n')); err != nil {
			t.Fatal(err)
		}
		tv := threadView(t, p, localThread)
		if len(tv.Requests) != 0 || len(tv.Resolved) != 1 || tv.Resolved[0].Key != r.Key {
			t.Fatal("ordered cancellation blocked or lost the resolution")
		}
		submitQuestion(t, p, link, r, "7")
		wire.expect(t, "", nil)
	})
}

func TestChildReceiptInFlightSurvivesParentClose(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		batch := questionBatch(t, p, "in-flight")
		wire := newQuestionWire(t, p, link)
		received := time.Now()
		wire.send(p, link, "t1", batch)
		<-time.After(time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "2", batch)
		before := onlyRequest(t, threadView(t, p, localThread))
		p.owner.Submit(CloseWindow{Window: "parent"})
		synctest.Wait()
		close(wire.release)
		r := onlyRequest(t, threadView(t, p, localThread))
		if !r.Actionable || r.ReceivedAt != received || r.Arrival != before.Arrival {
			t.Fatal("closing the presenter discarded the child's earlier wire receipt")
		}
		wire.expect(t, batch.RequestID, submitQuestion(t, p, link, r, "7"))
	})
}

func TestChildUnsubscribeFencesOlderReceiptsEvenWithParentOpen(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		wire := newQuestionWire(t, p, link)
		batch := questionBatch(t, p, "withdrawn")
		wire.send(p, link, "t1", batch)
		<-time.After(time.Second)
		p.owner.Submit(CloseWindow{Window: "child"})
		synctest.Wait()
		close(wire.release)
		if len(threadView(t, p, parent).Requests) != 0 {
			t.Fatal("the parent claimed a pre-unsubscribe receipt")
		}
		wire.expect(t, "", nil)
		<-time.After(time.Second)
		fresh := deliverQuestion(p, link, batch)
		r := onlyRequest(t, threadView(t, p, parent))
		if !r.Actionable || r.ReceivedAt != time.Now() {
			t.Fatal("the new delivery inherited the withdrawn receipt")
		}
		expectAnswer(t, fresh, string(submitQuestion(t, p, link, r, "7")))
	})
}

func TestChildSnapshotReusesItsReceiptAfterAPresentationGap(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		keep := ThreadKey{Endpoint: "local", Thread: "other"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		p.owner.Submit(OpenView{Window: "keep", Thread: keep})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		batch := questionBatch(t, p, "gap")
		first := deliverQuestion(p, link, batch)
		before := onlyRequest(t, threadView(t, p, parent))
		p.owner.Submit(CloseWindow{Window: "parent"})
		if len(threadView(t, p, keep).Requests) != 0 {
			t.Fatal("an unrelated view claimed the child request")
		}
		expectUnanswered(t, first)
		<-time.After(3 * time.Second)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "2", batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		expectSameQuestion(t, r, before)
		if !r.Actionable || &r.Params[0] != &before.Params[0] {
			t.Fatal("reattaching the same delivery replaced its verified draft input or lost the sender")
		}
		expectAnswer(t, first, string(submitQuestion(t, p, link, r, "7")))
	})
}

func TestRedeliveryDuringPresentationGapKeepsChildSender(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		keep := ThreadKey{Endpoint: "local", Thread: "other"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		p.owner.Submit(OpenView{Window: "keep", Thread: keep})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: localThread.Thread})
		wire := newQuestionWire(t, p, link)
		batch := questionBatch(t, p, "gap-redelivery")
		wire.release <- struct{}{}
		received := time.Now()
		wire.send(p, link, localThread.Thread, batch)
		before := onlyRequest(t, threadView(t, p, parent))
		key := RequestKey{Thread: localThread, Request: batch.RequestID}
		if before.Key != key || !before.Actionable || before.ReceivedAt != received {
			t.Fatal("the parent did not present the child's original actionable receipt")
		}

		p.owner.Submit(CloseWindow{Window: "parent"})
		if threads := settled(p).Threads(); len(threads) != 1 || threads[0] != keep {
			t.Fatalf("before redelivery, open threads = %v, want only %v", threads, keep)
		}
		<-time.After(time.Second)
		wire.send(p, link, localThread.Thread, batch)
		close(wire.release)
		wire.expect(t, "", nil)
		if len(threadView(t, p, keep).Requests) != 0 {
			t.Fatal("the unrelated view claimed the redelivered question")
		}

		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "3", batch)
		current := onlyRequest(t, threadView(t, p, localThread))
		expectSameQuestion(t, current, before)
		if !current.Actionable || &current.Params[0] != &before.Params[0] {
			t.Fatal("the child lost the replacement sender or the original verified input")
		}
		submitQuestion(t, p, link, current, "7")
		wire.expect(t, batch.RequestID, jsontext.Value(`{"answers":{"q1":{},"q2":{"text":"7"},"q3":{}}}`))
		expectQuestionSent(t, p, localThread, received)
		expectCorrections(t, p)
	})
}

func TestResolutionInAPresentationGapRetiresTheChildDelivery(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		p.owner.Submit(OpenView{Window: "keep", Thread: ThreadKey{Endpoint: "local", Thread: "other"}})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		first := p.request(link, p.next(link), "t1", "resolved-hidden")
		before := onlyRequest(t, threadView(t, p, parent))
		p.owner.Submit(CloseWindow{Window: "parent"})
		synctest.Wait()
		expectUnanswered(t, first)
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: before.Key.Request, Resolution: resolutionAnswered})
		synctest.Wait()
		expectWithdrawn(t, first)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		second := p.request(link, p.next(link), "t1", before.Key.Request)
		fresh := onlyRequest(t, threadView(t, p, localThread))
		if fresh.Arrival == before.Arrival || !fresh.Actionable {
			t.Fatal("the hidden resolution left the original receipt live")
		}
		p.owner.Submit(Answer{Link: link, Request: before.Key, Arrival: before.Arrival, Result: jsontext.Value(`{"decision":"decline"}`)})
		synctest.Wait()
		expectUnanswered(t, second)
		p.owner.Submit(Answer{Link: link, Request: fresh.Key, Arrival: fresh.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, second, `{"decision":"accept"}`)
	})
}

func TestCancelingOneWaiterLeavesOnlyTheLiveRequestActionable(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "reader", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		peer := p.request(link, p.next(link), "t1", "peer")
		header := requestHeader(p, link, p.next(link), "t1", "canceled")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := p.owner.Requested(ctx, link, rpc.MethodRequest, header)
			done <- err
		}()
		if len(threadView(t, p, localThread).Requests) != 2 {
			t.Fatal("the two live callbacks were not both presented")
		}
		cancel()
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled callback returned %v", err)
		}
		r := onlyRequest(t, threadView(t, p, localThread))
		if !r.Actionable || r.Key.Request != "peer" {
			t.Fatal("a dead sender displaced the other live offer")
		}
		p.owner.Submit(Answer{Link: link, Request: r.Key, Arrival: r.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		expectAnswer(t, peer, `{"decision":"accept"}`)
	})
}

func TestDirectSnapshotMovesTheChildCardAndResolvesItOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		parent := ThreadKey{Endpoint: "local", Thread: "parent"}
		p.owner.Submit(OpenView{Window: "parent", Thread: parent})
		synctest.Wait()
		link := p.link("local")
		p.event(link, parent.Thread, "dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: parent.Thread, ChildID: "t1"})
		batch := questionBatch(t, p, "shared-child")
		first := deliverQuestion(p, link, batch)
		before := onlyRequest(t, threadView(t, p, parent))
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(OpenView{Window: "child", Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "2", batch)
		r := onlyRequest(t, threadView(t, p, localThread))
		expectSameQuestion(t, r, before)
		if !r.Actionable || len(settled(p).PendingDecisions()) != 1 {
			t.Fatal("the direct snapshot created a second card or lost the child sender")
		}
		expectAnswer(t, first, string(submitQuestion(t, p, link, r, "7")))
		p.event(link, "t1", methodResolved, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: batch.RequestID, Resolution: resolutionAnswered})
		if len(settled(p).PendingDecisions()) != 0 {
			t.Fatal("resolution left a second copy of the child request open")
		}
	})
}

func TestSnapshotWithoutTheSourceRequestRetiresItsSender(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "reader", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		batch := questionBatch(t, p, "omitted")
		first := deliverQuestion(p, link, batch)
		before := onlyRequest(t, threadView(t, p, localThread))
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- questionSnapshot(link, "1")
		if len(threadView(t, p, localThread).Requests) != 0 {
			t.Fatal("the snapshot resurrected an expired source request")
		}
		expectWithdrawn(t, first)
		second := deliverQuestion(p, link, batch)
		after := onlyRequest(t, threadView(t, p, localThread))
		if !after.Actionable || before.Arrival == after.Arrival {
			t.Fatal("a new offer inherited the dead snapshot sender or its input")
		}
		expectAnswer(t, second, string(submitQuestion(t, p, link, after, "8")))
	})
}
