package state

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func (w *modelWorld) serveCalls() {
	for len(w.calls) > 0 {
		call := w.calls[0]
		w.calls = w.calls[1:]
		w.results = append(w.results, w.serve(call))
	}
}

func (w *modelWorld) deliverResults() {
	for len(w.results) > 0 {
		r := w.results[0]
		w.results = w.results[1:]
		w.deliverResult(r)
	}
}

func (w *modelWorld) deliverOutbox(d *fakeDaemon) {
	for w.deliverNext(d) {
	}
	for len(d.inflight) > 0 {
		w.deliverRequest(d, 0)
	}
}

func (w *modelWorld) deliverInOrder(d *fakeDaemon, responseFirst bool) {
	if responseFirst {
		w.deliverResults()
		w.deliverOutbox(d)
		return
	}
	w.deliverOutbox(d)
	w.deliverResults()
}

func (w *modelWorld) deltas(d *fakeDaemon, th *truthThread, texts ...string) {
	for _, text := range texts {
		w.appendDelta(d, th, []byte(text))
	}
}

func openedSubscribed(t *testing.T, seed uint64) (*modelWorld, *fakeDaemon, ThreadKey) {
	w := newModelWorld(t, seed, &modelCoverage{})
	d := w.daemon("local")
	key := ThreadKey{Endpoint: d.id, Thread: "t1"}
	w.handle(OpenView{Window: "w1", Thread: key})
	if !d.want {
		t.Fatal("opening a view on an idle endpoint did not request a connection")
	}
	w.connect(d)
	d.subs[key.Thread] = true
	return w, d, key
}

func TestSnapshotCutsSplitPendingSameItemDeltasExactlyOnce(t *testing.T) {
	for _, responseFirst := range []bool{true, false} {
		w, d, key := openedSubscribed(t, 7)
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, "a", "가", "😀")
		w.serveCalls()
		w.deltas(d, th, "é", "\n")
		w.deliverInOrder(d, responseFirst)
		w.settle()
		w.verify()

		w.deltas(d, th, "b", "日本")
		w.handle(Refresh{Thread: key})
		w.deltas(d, th, "z")
		w.serveCalls()
		w.deltas(d, th, " ", "끝")
		w.deliverInOrder(d, responseFirst)
		w.settle()
		w.verify()
		if w.seen.replacements != 1 {
			t.Fatalf("the refresh used %d in-slot replacements, want 1", w.seen.replacements)
		}
		if w.seen.coalesced == 0 {
			t.Fatal("no coalesced same-item envelope reached the client")
		}
	}
}

func TestDelayedSnapshotsForTwoThreadsKeepTheirOwnCuts(t *testing.T) {
	w, d, first := openedSubscribed(t, 11)
	second := ThreadKey{Endpoint: d.id, Thread: "t2"}
	w.handle(OpenView{Window: "w2", Thread: second})
	d.subs[second.Thread] = true
	one, two := d.threads[first.Thread], d.threads[second.Thread]
	w.startTurn(d, one)
	w.startTurn(d, two)
	w.startItem(d, one)
	w.startItem(d, two)
	w.deltas(d, one, "one-a")
	w.deltas(d, two, "two-a")
	opens := w.takeCalls(methodOpen)
	firstOpen, secondOpen := opens[0], opens[1]
	w.results = append(w.results, w.serve(firstOpen))
	w.deltas(d, two, "two-b")
	w.deltas(d, one, "one-b")
	w.results = append(w.results, w.serve(secondOpen))
	w.deltas(d, one, "one-c")
	w.deltas(d, two, "two-c")
	w.deliverOutbox(d)
	w.results[0], w.results[1] = w.results[1], w.results[0]
	w.deliverResults()
	w.settle()
	w.verify()
}

func (w *modelWorld) takeCalls(method string) []effect {
	var taken []effect
	w.calls = slices.DeleteFunc(w.calls, func(e effect) bool {
		call, ok := e.(callEffect)
		if ok && call.method == method {
			taken = append(taken, e)
		}
		return ok && call.method == method
	})
	return taken
}

func TestStraddlingEnvelopeForcesResyncWithoutGuessingASuffix(t *testing.T) {
	for _, responseFirst := range []bool{true, false} {
		w, d, key := openedSubscribed(t, 13)
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, "a", "b")
		w.serveCalls()
		d.outbox[len(d.outbox)-1].sealed = false
		w.deltas(d, th, "suffix")
		w.deliverInOrder(d, responseFirst)
		if w.resyncs != 1 {
			t.Fatalf("a straddling envelope caused %d resyncs, want 1", w.resyncs)
		}
		tv, ok := w.m.view().Thread(key)
		if !ok || tv.Live || !tv.Offline {
			t.Fatalf("after a broken stream the view is %+v, want frozen and offline", tv)
		}
		expectNoTail(t, tv)
	}
}

func expectNoTail(t *testing.T, tv *ThreadView) {
	t.Helper()
	for _, turn := range tv.Turns {
		for _, item := range turn.Items {
			if len(item.Tail) != 0 {
				t.Fatalf("item %s applied %q from the straddling envelope", item.Key.Item, item.Tail)
			}
		}
	}
}

func TestSameThreadIDOnTwoEndpointsStaysDistinct(t *testing.T) {
	w, local, key := openedSubscribed(t, 17)
	box := w.daemon("box")
	other := ThreadKey{Endpoint: box.id, Thread: key.Thread}
	w.handle(OpenView{Window: "w1", Thread: other})
	w.connect(box)
	box.subs[other.Thread] = true
	w.settle()
	for _, d := range []*fakeDaemon{local, box} {
		th := d.threads[key.Thread]
		w.startTurn(d, th)
		w.startItem(d, th)
		w.deltas(d, th, string(d.id))
	}
	w.settle()
	w.verify()
	v := w.m.view()
	a, _ := v.Thread(key)
	b, _ := v.Thread(other)
	if w.resolveText(a.Turns[0].Items[0]) != "local" || w.resolveText(b.Turns[0].Items[0]) != "box" {
		t.Fatalf("thread %s mixed endpoints: local reads %q, box reads %q", key.Thread, w.resolveText(a.Turns[0].Items[0]), w.resolveText(b.Turns[0].Items[0]))
	}
}

func TestSandboxSelectionSurvivesFallbackAndRefresh(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "workspace-write"})
		tv := threadView(t, p, localThread)
		if tv.Sandbox != "workspace-write" || tv.EffectiveSandbox != "" {
			t.Fatalf("before a report, selected %q, effective %q", tv.Sandbox, tv.EffectiveSandbox)
		}

		p.event(p.link("local"), "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{
			ThreadID: "t1", Cause: "missing backend", Choice: "dangerouslyAccept",
		})
		tv = threadView(t, p, localThread)
		if tv.Sandbox != "workspace-write" || tv.EffectiveSandbox != "off" {
			t.Fatalf("after fallback, selected %q, effective %q", tv.Sandbox, tv.EffectiveSandbox)
		}

		p.owner.Submit(Refresh{Thread: localThread})
		expectThreadSandbox(t, threadView(t, p, localThread), "workspace-write", "off")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "")
	})
}

func holdSandboxReply(p *fakePort, method string) chan<- answer {
	reply := make(chan answer, 1)
	p.handle(method, func(ctx context.Context, _ portCall) (any, error) {
		select {
		case a := <-reply:
			return a.result, a.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	return reply
}

func expectSandboxRead(t *testing.T, p *fakePort, count int) {
	t.Helper()
	reads := p.calls("thread/read")
	if len(reads) != count {
		t.Fatalf("got %d thread reads, want %d", len(reads), count)
	}
	read := reads[count-1]
	if read.link != p.link(localThread.Endpoint) || read.params != (rpc.ThreadReadParams{ThreadID: localThread.Thread}) || read.op.OperationID != "" {
		t.Fatalf("want a metadata-only read on the current thread link, got %+v", read)
	}
}

func TestThreadStartSeparatesSandboxSelectionFromConfinement(t *testing.T) {
	available := &rpc.SandboxCapabilities{Available: true}
	confined := &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true}
	for _, tc := range []struct {
		name     string
		approval string
		caps     *rpc.SandboxCapabilities
		start    rpc.ThreadStartResponse
		before   string
		after    string
	}{
		{"effective beats policy", "ask", available, rpc.ThreadStartResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"}, Sandbox: rpc.SandboxPolicy{Type: "workspaceWrite"}}, "off", ""},
		{"reported confinement", "ask", available, rpc.ThreadStartResponse{EffectiveSandbox: confined}, "workspace-write", ""},
		{"legacy policy", "ask", nil, rpc.ThreadStartResponse{Sandbox: rpc.SandboxPolicy{Type: "workspaceWrite"}}, "workspace-write", ""},
		{"empty effective keeps policy", "ask", available, rpc.ThreadStartResponse{EffectiveSandbox: &rpc.EffectiveSandbox{}, Sandbox: rpc.SandboxPolicy{Type: "readOnly"}}, "read-only", "read-only"},
		{"pending fallback", "ask", nil, rpc.ThreadStartResponse{SandboxFallback: &rpc.SandboxFallback{Cause: "missing backend"}}, "off", ""},
		{"unavailable", "ask", &rpc.SandboxCapabilities{}, rpc.ThreadStartResponse{EffectiveSandbox: confined}, "off", "off"},
		{"yolo", "yolo", available, rpc.ThreadStartResponse{EffectiveSandbox: confined}, "off", "off"},
		{"never", "never", nil, rpc.ThreadStartResponse{}, "off", "off"},
		{"no report", "ask", available, rpc.ThreadStartResponse{}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.caps.ReceiptMethods = append(p.caps.ReceiptMethods, methodThreadStart)
				p.caps.Sandbox = tc.caps
				p.handle(methodThreadStart, func(context.Context, portCall) (any, error) {
					start := tc.start
					start.Thread, start.ApprovalPolicy = row("t1", 1), tc.approval
					return start, nil
				})
				turn := holdSandboxReply(p, methodTurnStart)
				p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "read-only"})
				p.owner.Submit(NewThread{Window: "w1", Endpoint: "local", Draft: Draft{Text: "hello", Revision: 1}})
				expectThreadSandbox(t, threadView(t, p, localThread), "read-only", tc.before)
				turn <- answer{result: turnNote{Turn: liveTurn{ID: "first", Status: turnInProgress}}}
				expectThreadSandbox(t, threadView(t, p, localThread), "read-only", tc.after)
				expectSandboxRead(t, p, 1)
				turns := p.calls(methodTurnStart)
				if !oneReceipted(turns) {
					t.Fatalf("first turn calls: %+v", turns)
				}
				if policy := turns[0].params.(rpc.TurnStartParams).SandboxPolicy; policy == nil || policy.Type != "readOnly" {
					t.Fatalf("first turn policy %+v, want readOnly", policy)
				}
			})
		})
	}
}

func expectThreadSandbox(t *testing.T, tv *ThreadView, selected, effective string) {
	t.Helper()
	if tv.Sandbox != selected || tv.EffectiveSandbox != effective {
		t.Fatalf("selected %q, effective %q; want %q and %q", tv.Sandbox, tv.EffectiveSandbox, selected, effective)
	}
}

func startConfinedThread(t *testing.T, p *fakePort) {
	t.Helper()
	p.handle(methodThreadStart, func(context.Context, portCall) (any, error) {
		return rpc.ThreadStartResponse{
			Thread: row("t1", 1), ApprovalPolicy: "ask", EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true},
		}, nil
	})
	p.handle(methodTurnStart, func(_ context.Context, call portCall) (any, error) {
		return turnNote{Turn: liveTurn{ID: call.op.OperationID, Status: turnInProgress}}, nil
	})
	p.owner.Submit(Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true})
	p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
	tv := threadView(t, p, localThread)
	expectThreadSandbox(t, tv, "", "workspace-write")
	if !tv.OuterSandbox {
		t.Fatal("the initial report lost the outer sandbox")
	}
}

func TestAcceptedSandboxOverrideRefreshesEffectiveMode(t *testing.T) {
	confirmed := answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only", OuterSandbox: true}}}
	fallback := answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"}}}
	missing := answer{result: rpc.ThreadReadResponse{}}
	for _, tc := range []struct {
		name      string
		mode      string
		policy    string
		pending   string
		reply     answer
		effective string
		outer     bool
	}{
		{"off before read", "off", "dangerFullAccess", "off", missing, "off", false},
		{"confirmed", "read-only", "readOnly", "", confirmed, "read-only", true},
		{"failed read", "read-only", "readOnly", "", answer{err: context.DeadlineExceeded}, "", false},
		{"server fallback", "read-only", "readOnly", "", fallback, "off", false},
		{"missing report", "read-only", "readOnly", "", missing, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				startConfinedThread(t, p)
				read := holdSandboxReply(p, "thread/read")
				assertThreadSandboxSwitch(t, p, 1, tc.mode, tc.policy)
				expectSandboxRead(t, p, 1)
				tv := threadView(t, p, localThread)
				expectThreadSandbox(t, tv, tc.mode, tc.pending)
				if tv.OuterSandbox {
					t.Fatal("accepted override retained the previous outer sandbox")
				}
				read <- tc.reply
				tv = threadView(t, p, localThread)
				expectThreadSandbox(t, tv, tc.mode, tc.effective)
				if tv.OuterSandbox != tc.outer {
					t.Fatalf("outer sandbox %v, want %v", tv.OuterSandbox, tc.outer)
				}
			})
		})
	}
}

func TestTurnWithoutSandboxPolicyKeepsReportedConfinement(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "hello", Revision: 1}})
		tv := threadView(t, p, localThread)
		expectThreadSandbox(t, tv, "", "workspace-write")
		turns := p.calls(methodTurnStart)
		if !oneReceipted(turns) || turns[0].params.(rpc.TurnStartParams).SandboxPolicy != nil {
			t.Fatalf("want one turn without a sandbox override, got %+v", turns)
		}
		if reads := p.calls("thread/read"); !tv.OuterSandbox || len(reads) != 0 {
			t.Fatalf("turn without an override left outer sandbox %v and issued reads %+v", tv.OuterSandbox, reads)
		}
	})
}

func TestOlderSandboxReadCannotReplaceANewerOverride(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		first := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectSandboxRead(t, p, 1)
		second := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 2, "off", "dangerFullAccess")
		expectSandboxRead(t, p, 2)
		first <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
		expectThreadSandbox(t, threadView(t, p, localThread), "off", "off")
		second <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off", OuterSandbox: true}}}
		tv := threadView(t, p, localThread)
		expectThreadSandbox(t, tv, "off", "off")
		if !tv.OuterSandbox {
			t.Fatal("the older reply discarded the current read")
		}
	})
}

func TestTurnReceiptRefreshesSandboxOnTheReconnectedLink(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "read-only"})
		p.handle("thread/read", func(context.Context, portCall) (any, error) {
			return rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"}}, nil
		})
		sendAcrossALoss(t, p, func(context.Context, portCall) (any, error) {
			return rpc.OperationRecord{State: "succeeded", Method: methodTurnStart, Result: jsontext.Value(`{"turn":{"id":"first","status":"inProgress"}}`)}, nil
		})
		expectSandboxRead(t, p, 1)
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "off")
	})
}

func TestSandboxChoiceNotificationSupersedesPendingRead(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		read := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectSandboxRead(t, p, 1)
		p.event(p.link("local"), "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: "t1", Choice: "dangerouslyAccept"})
		read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "off")
	})
}

func finishSandboxHistoryOpen(t *testing.T, p *fakePort, open chan<- answer, cut string) *ThreadView {
	t.Helper()
	open <- answer{result: rpc.HistorySnapshot{
		HistoryID: "history", Thread: row("t1", 1), PathRevision: "path",
		StreamID: streamOf(p.link("local")), CutOrdinal: cut, PendingRequests: []rpc.PendingRequest{},
	}}
	tv := threadView(t, p, localThread)
	if !tv.Live || tv.Opening {
		t.Fatalf("history at cut %s left live %v, opening %v", cut, tv.Live, tv.Opening)
	}
	return tv
}

func TestSandboxChoiceDuringInitialHistoryOpen(t *testing.T) {
	for _, tc := range []struct{ name, cut string }{
		{"before notification", "0"},
		{"covers notification", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(methodTurnStart, turnStarted)
				open := holdSandboxReply(p, methodOpen)
				read := holdSandboxReply(p, "thread/read")
				start := holdThreadStart(t, p, "read-only", NewThread{Window: "w1", Endpoint: "local", Draft: Draft{Text: "hello", Revision: 1}})
				start <- answer{result: rpc.ThreadStartResponse{Thread: row("t1", 1), EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write"}}}
				tv := threadView(t, p, localThread)
				if !tv.Opening || tv.Live {
					t.Fatal("the first turn did not overlap the initial history open")
				}
				expectThreadSandbox(t, tv, "read-only", "")
				expectSandboxRead(t, p, 1)
				p.event(p.link("local"), "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: "t1", Choice: "dangerouslyAccept"})
				expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "off")
				read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
				expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "off")
				expectThreadSandbox(t, finishSandboxHistoryOpen(t, p, open, tc.cut), "read-only", "off")
			})
		})
	}
}

func TestReplayedSandboxChoiceDoesNotCancelNewerRead(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		if !threadView(t, p, localThread).Opening {
			t.Fatal("history refresh did not start")
		}
		p.event(p.link("local"), "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: "t1", Choice: "dangerouslyAccept"})
		expectThreadSandbox(t, threadView(t, p, localThread), "", "off")
		read := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectSandboxRead(t, p, 1)
		expectThreadSandbox(t, finishSandboxHistoryOpen(t, p, open, "0"), "read-only", "")
		read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "read-only")
	})
}

func queueSandboxChoiceBehindContent(t *testing.T, p *fakePort) chan<- answer {
	t.Helper()
	content := holdSandboxReply(p, methodContent)
	link := p.link("local")
	ordinal := rpc.FormatDecimal(p.next(link))
	p.owner.Notified(link, rpc.MethodEvent, mustJSON(t, rpc.EventParams{
		StreamID: streamOf(link), FirstOrdinal: ordinal, LastOrdinal: ordinal, ThreadID: "t1", Method: "item/completed",
		ParamsContent: &rpc.ContentReference{
			Source: rpc.ContentSource{Kind: "live", StreamID: streamOf(link)}, ContentID: "c1",
			Field: "params", Encoding: "json", Total: "2", Digest: strings.Repeat("0", 64),
		},
	}))
	p.event(link, "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: "t1", Choice: "dangerouslyAccept"})
	settled(p)
	if len(p.calls(methodContent)) != 1 {
		t.Fatal("the spilled event did not block live delivery")
	}
	return content
}

func TestQueuedResolutionRejectsStaleAnswerOnReusedID(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "reader", Thread: localThread})
		settled(p)
		link := p.link("local")
		wire := newQuestionWire(t, p, link)
		close(wire.release)
		offer := p.pending("reused", "item/commandExecution/requestApproval", []byte(`{"threadId":"t1","command":"make test"}`))
		wire.send(p, link, "t1", offer)
		old := onlyRequest(t, threadView(t, p, localThread))
		if !old.Actionable {
			t.Fatal("the original approval was not actionable")
		}

		content := queueSandboxChoiceBehindContent(t, p)
		resolvedAt := p.next(link)
		ordinal := rpc.FormatDecimal(resolvedAt)
		event := rpc.EventParams{
			StreamID: streamOf(link), FirstOrdinal: ordinal, LastOrdinal: ordinal, ThreadID: "t1", Method: methodResolved,
			Params: mustJSON(t, rpc.ServerRequestResolvedNotification{ThreadID: "t1", RequestID: offer.RequestID, Resolution: resolutionAnswered}),
		}
		frame := mustJSON(t, map[string]any{"jsonrpc": "2.0", "method": rpc.MethodEvent, "params": event})
		if _, err := wire.server.Write(append(frame, '\n')); err != nil {
			t.Fatal(err)
		}
		wire.send(p, link, "t1", offer)
		for _, r := range threadView(t, p, localThread).Requests {
			if r.Arrival == old.Arrival && r.Actionable {
				t.Errorf("the replacement sender reactivated resolved arrival %d", old.Arrival)
			}
		}
		p.owner.Submit(Answer{Link: link, Request: old.Key, Arrival: old.Arrival, Result: jsontext.Value(`{"decision":"accept"}`)})
		wire.expect(t, "", nil)

		open := holdSandboxReply(p, methodOpen)
		content <- answer{err: rpc.NativeKind(rpc.ErrorExpired)}
		open <- questionSnapshot(link, rpc.FormatDecimal(resolvedAt+1), offer)
		fresh := onlyRequest(t, threadView(t, p, localThread))
		if fresh.Key != old.Key || fresh.Arrival == old.Arrival || !fresh.Actionable {
			t.Fatalf("after the new snapshot, want a fresh actionable delivery of %v, got %+v", old.Key, fresh)
		}
		const decline = `{"decision":"decline"}`
		p.owner.Submit(Answer{Link: link, Request: fresh.Key, Arrival: fresh.Arrival, Result: jsontext.Value(decline)})
		wire.expect(t, offer.RequestID, jsontext.Value(decline))
		expectCorrections(t, p)
	})
}

func TestQueuedSandboxChoiceSurvivesContentExpiry(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		read := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "workspace-write", "workspaceWrite")
		expectSandboxRead(t, p, 1)
		expectThreadSandbox(t, threadView(t, p, localThread), "workspace-write", "workspace-write")
		content := queueSandboxChoiceBehindContent(t, p)
		expectThreadSandbox(t, threadView(t, p, localThread), "workspace-write", "off")
		content <- answer{err: rpc.NativeKind(rpc.ErrorExpired)}
		tv := threadView(t, p, localThread)
		if !tv.Live || opensOf(p, "t1") != 2 {
			t.Fatal("the expired content did not reopen history")
		}
		expectThreadSandbox(t, tv, "workspace-write", "off")
		read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write"}}}
		expectThreadSandbox(t, threadView(t, p, localThread), "workspace-write", "off")
	})
}

func TestQueuedSandboxChoiceInvalidatesPendingRead(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		read := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectSandboxRead(t, p, 1)
		content := queueSandboxChoiceBehindContent(t, p)
		read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
		expectNoSandboxConfinement(t, p)
		content <- answer{err: rpc.NativeKind(rpc.ErrorExpired)}
		expectNoSandboxConfinement(t, p)
		if opensOf(p, "t1") != 2 {
			t.Fatal("the expired content did not force a new snapshot")
		}
	})
}

func expectNoSandboxConfinement(t *testing.T, p *fakePort) {
	t.Helper()
	tv := threadView(t, p, localThread)
	if !tv.Live || tv.Sandbox != "read-only" || tv.EffectiveSandbox != "" && tv.EffectiveSandbox != "off" {
		t.Fatalf("after queued fallback: live %v, selected %q, effective %q", tv.Live, tv.Sandbox, tv.EffectiveSandbox)
	}
}

func TestSandboxReadCannotCrossThreadReopen(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		startConfinedThread(t, p)
		read := holdSandboxReply(p, "thread/read")
		assertThreadSandboxSwitch(t, p, 1, "read-only", "readOnly")
		expectSandboxRead(t, p, 1)
		p.owner.Submit(CloseView{Window: "w1", Thread: localThread})
		settled(p)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "")
		read <- answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "read-only"}}}
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "")
	})
}

func expectLocalDraftSandbox(t *testing.T, v *View, want string) {
	t.Helper()
	endpoints := v.Endpoints()
	at := slices.IndexFunc(endpoints, func(ep EndpointView) bool { return ep.ID == "local" })
	if at < 0 {
		t.Fatal("missing local endpoint")
	}
	if got := endpoints[at].DraftSandbox; got != want {
		t.Fatalf("local draft sandbox %q, want %q", got, want)
	}
}

func sendToPanelThread(t *testing.T, p *fakePort, call Call) (*ThreadView, *rpc.SandboxPolicy) {
	t.Helper()
	before := len(p.calls(methodTurnStart))
	p.owner.Submit(call)
	key := sendAfterPanelStart(t, p, call)
	return sentSandboxPolicy(t, p, key, before)
}

func sendAfterPanelStart(t *testing.T, p *fakePort, call Call) ThreadKey {
	t.Helper()
	done, ok := settled(p).Call(call.ID)
	if !ok || done.State != CallSucceeded {
		t.Fatalf("%s did not succeed: %+v", call.Method, done)
	}
	start, err := decode[rpc.ThreadStartResponse](done.Result)
	if err != nil || start.Thread.ID == "" {
		t.Fatalf("%s returned no thread: %s (%v)", call.Method, done.Result, err)
	}
	key := DraftKey{Endpoint: done.Endpoint, Window: "w1", Thread: start.Thread.ID}
	p.owner.Submit(OpenView{Window: key.Window, Thread: key.thread()})
	p.owner.Submit(Send{Key: key, Draft: Draft{Text: "hello", Revision: 1}})
	return key.thread()
}

func sentSandboxPolicy(t *testing.T, p *fakePort, key ThreadKey, before int) (*ThreadView, *rpc.SandboxPolicy) {
	t.Helper()
	tv := threadView(t, p, key)
	turns := p.calls(methodTurnStart)
	if len(turns) != before+1 {
		t.Fatalf("sent %d turns for %v, want one", len(turns)-before, key)
	}
	params := turns[before].params.(rpc.TurnStartParams)
	if params.ThreadID != key.Thread || turns[before].link.Endpoint != key.Endpoint {
		t.Fatalf("turn sent to %s/%s, want %v", turns[before].link.Endpoint, params.ThreadID, key)
	}
	return tv, params.SandboxPolicy
}

func holdThreadStart(t *testing.T, p *fakePort, mode string, request Intent) chan<- answer {
	t.Helper()
	reply := holdSandboxReply(p, methodThreadStart)
	p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: mode})
	p.owner.Submit(request)
	expectLocalDraftSandbox(t, settled(p), mode)
	return reply
}

func TestLatePanelStartPreservesNewerSandboxState(t *testing.T) {
	for _, tc := range []struct {
		name, mode, policy, effective string
		read                          answer
	}{
		{"accepted off", "off", "dangerFullAccess", "off", answer{result: rpc.ThreadReadResponse{EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"}}}},
		{"cleared after override", "read-only", "readOnly", "", answer{err: context.DeadlineExceeded}},
		{"fallback before start result", "workspace-write", "", "off", answer{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(methodTurnStart, turnStarted)
				start := holdThreadStart(t, p, "workspace-write", Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true})
				thread := row("t1", 1)
				p.event(p.link("local"), "t1", "thread/started", rpc.ThreadStartedNotification{Thread: thread})
				p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
				settled(p)
				if tc.policy == "" {
					p.event(p.link("local"), "t1", "dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: "t1", Choice: "dangerouslyAccept"})
					expectThreadSandbox(t, threadView(t, p, localThread), "", "off")
				} else {
					read := holdSandboxReply(p, "thread/read")
					assertThreadSandboxSwitch(t, p, 1, tc.mode, tc.policy)
					expectSandboxRead(t, p, 1)
					read <- tc.read
					expectThreadSandbox(t, threadView(t, p, localThread), tc.mode, tc.effective)
				}
				start <- answer{result: rpc.ThreadStartResponse{
					Thread: thread, Model: "start-model", EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true},
				}}
				tv := threadView(t, p, localThread)
				expectThreadSandbox(t, tv, tc.mode, tc.effective)
				if tv.Model != "start-model" || tv.OuterSandbox {
					t.Fatalf("late start left model %q, outer sandbox %v", tv.Model, tv.OuterSandbox)
				}
			})
		})
	}
}

func TestLatePanelStartFillsReportWithoutChangingUnsentSandbox(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		start := holdThreadStart(t, p, "workspace-write", Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true})
		thread := row("t1", 1)
		p.event(p.link("local"), "t1", "thread/started", rpc.ThreadStartedNotification{Thread: thread})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "read-only"})
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "")
		start <- answer{result: rpc.ThreadStartResponse{
			Thread: thread, EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true},
		}}
		tv := threadView(t, p, localThread)
		expectThreadSandbox(t, tv, "read-only", "workspace-write")
		if !tv.OuterSandbox {
			t.Fatal("the unsent picker change suppressed the start's outer sandbox report")
		}
	})
}

type pendingSandboxStart struct {
	request Intent
	thread  string
	mode    string
	policy  string
	reply   chan<- answer
}

func (s pendingSandboxStart) finish(t *testing.T, p *fakePort) {
	t.Helper()
	before := len(p.calls(methodTurnStart))
	s.reply <- answer{result: rpc.ThreadStartResponse{Thread: row(s.thread, 1)}}
	if call, ok := s.request.(Call); ok {
		sendAfterPanelStart(t, p, call)
	}
	tv, policy := sentSandboxPolicy(t, p, ThreadKey{Endpoint: "local", Thread: s.thread}, before)
	if tv.Sandbox != s.mode || policy == nil || policy.Type != s.policy {
		t.Fatalf("thread %s selected %q and sent %+v, want %q and %q", s.thread, tv.Sandbox, policy, s.mode, s.policy)
	}
}

func connectPendingStart(t *testing.T, p *fakePort, method string) {
	t.Helper()
	if len(p.calls(method)) != 0 {
		t.Fatalf("%s dispatched before the connection was ready", method)
	}
	if err := p.Connect("local"); err != nil {
		t.Fatal(err)
	}
	settled(p)
}

func checkOverlappingSandboxStarts(t *testing.T, first, second Intent) {
	t.Helper()
	t.Run("waiting for connection", func(t *testing.T) {
		withOwner(t, func(t *testing.T, p *fakePort) {
			p.handle(methodTurnStart, turnStarted)
			p.owner.PhaseChanged(client.PhaseChange{Link: p.link("local"), Phase: client.PhaseConnecting})
			reply := holdThreadStart(t, p, "read-only", first)
			p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "off"})
			expectLocalDraftSandbox(t, settled(p), "off")
			connectPendingStart(t, p, methodThreadStart)
			pendingSandboxStart{request: first, thread: "t1", mode: "read-only", policy: "readOnly", reply: reply}.finish(t, p)
			expectLocalDraftSandbox(t, settled(p), "off")
		})
	})
	for _, tc := range []struct {
		name       string
		order      [2]int
		afterFirst string
	}{
		{"in order", [2]int{0, 1}, "off"},
		{"reversed", [2]int{1, 0}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(methodTurnStart, turnStarted)
				starts := [2]pendingSandboxStart{
					{request: first, thread: "t1", mode: "read-only", policy: "readOnly"},
					{request: second, thread: "t2", mode: "off", policy: "dangerFullAccess"},
				}
				for i := range starts {
					starts[i].reply = holdThreadStart(t, p, starts[i].mode, starts[i].request)
				}
				starts[tc.order[0]].finish(t, p)
				expectLocalDraftSandbox(t, settled(p), tc.afterFirst)
				starts[tc.order[1]].finish(t, p)
				expectLocalDraftSandbox(t, settled(p), "")
			})
		})
	}
}

func TestOverlappingPanelStartsCaptureDraftSandbox(t *testing.T) {
	first := Call{ID: "first", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true}
	second := first
	second.ID = "second"
	checkOverlappingSandboxStarts(t, first, second)
}

func TestOverlappingComposerStartsCaptureDraftSandbox(t *testing.T) {
	first := NewThread{Window: "w1", Endpoint: "local", Draft: Draft{Text: "first", Revision: 1}}
	second := NewThread{Window: "w2", Endpoint: "local", Draft: Draft{Text: "second", Revision: 1}}
	checkOverlappingSandboxStarts(t, first, second)
}

func TestComposerRetryUsesRetainedDraftSandbox(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		start := holdThreadStart(t, p, "read-only", NewThread{Window: "w1", Endpoint: "local", Draft: Draft{Text: "hello", Revision: 1}})
		start <- answer{err: &rpc.RPCError{Code: -32602, Message: "invalid directory"}}
		v := settled(p)
		expectLocalDraftSandbox(t, v, "read-only")
		retry := Retry{OperationID: expectMutation(t, v, MutationFailed).OperationID}
		reply := holdSandboxReply(p, methodThreadStart)
		p.owner.Submit(retry)
		settled(p)
		p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "off"})
		settled(p)
		pendingSandboxStart{request: retry, thread: "t1", mode: "read-only", policy: "readOnly", reply: reply}.finish(t, p)
		expectLocalDraftSandbox(t, settled(p), "off")
	})
}

func TestPanelForkCapturesSandboxBeforeSourceChanges(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		p.owner.PhaseChanged(client.PhaseChange{Link: p.link("local"), Phase: client.PhaseConnecting})
		reply := holdSandboxReply(p, "thread/fork")
		fork := Call{ID: "fork", Endpoint: "local", Method: "thread/fork", Params: rpc.ThreadForkParams{ThreadID: "t1", LastTurnID: "turn-1"}, Operation: true}
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "read-only"})
		p.owner.Submit(fork)
		settled(p)
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "off"})
		settled(p)
		connectPendingStart(t, p, fork.Method)
		pendingSandboxStart{request: fork, thread: "fork", mode: "read-only", policy: "readOnly", reply: reply}.finish(t, p)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		expectThreadSandbox(t, threadView(t, p, localThread), "off", "")
	})
}

func TestPanelStartConsumesDraftSandboxOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		p.handle(methodThreadStart, func(context.Context, portCall) (any, error) {
			return rpc.ThreadStartResponse{
				Thread: row("t1", 1), ApprovalPolicy: "never", EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off"},
			}, nil
		})
		p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "read-only"})
		call := Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true}
		tv, policy := sendToPanelThread(t, p, call)
		expectThreadSandbox(t, tv, "read-only", "off")
		expectLocalDraftSandbox(t, settled(p), "")
		if policy == nil || policy.Type != "readOnly" {
			t.Fatalf("first thread sent sandboxPolicy %+v, want readOnly", policy)
		}

		p.handle(methodThreadStart, func(context.Context, portCall) (any, error) {
			return rpc.ThreadStartResponse{Thread: row("t2", 2), Sandbox: rpc.SandboxPolicy{Type: "workspaceWrite"}}, nil
		})
		call.ID = "next"
		tv, policy = sendToPanelThread(t, p, call)
		expectThreadSandbox(t, tv, "", "workspace-write")
		if policy != nil {
			t.Fatalf("later thread sent sandboxPolicy %+v without a new choice", policy)
		}
	})
}

func TestPanelStartReceiptUpdatesOpenThreadConfinement(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.caps.ReceiptMethods = append(p.caps.ReceiptMethods, methodThreadStart)
		p.handle(methodThreadStart, func(_ context.Context, call portCall) (any, error) {
			return nil, &rpc.UnknownOutcomeError{Method: call.op.Method, OperationID: call.op.OperationID, Cause: context.DeadlineExceeded}
		})
		raw := mustJSON(t, rpc.ThreadStartResponse{
			Thread: row("t1", 1), ApprovalPolicy: "ask", EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true},
		})
		p.handle(methodOperationRead, func(context.Context, portCall) (any, error) {
			return rpc.OperationRecord{Method: methodThreadStart, State: "succeeded", Result: raw}, nil
		})
		p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "read-only"})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		expectThreadSandbox(t, threadView(t, p, localThread), "", "")
		p.owner.Submit(Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true})
		tv := threadView(t, p, localThread)
		expectThreadSandbox(t, tv, "read-only", "workspace-write")
		if !tv.OuterSandbox {
			t.Fatal("the recovered start lost the outer sandbox")
		}
		expectLocalDraftSandbox(t, settled(p), "")
	})
}

func TestPanelCallsWithoutANewThreadPreserveSandboxChoices(t *testing.T) {
	start := Call{ID: "new", Endpoint: "local", Method: methodThreadStart, Params: rpc.ThreadStartParams{}, Operation: true}
	resume := Call{ID: "resume", Endpoint: "local", Method: "thread/resume", Params: rpc.ThreadResumeParams{ThreadID: "t1"}}
	for _, tc := range []struct {
		name   string
		call   Call
		result rpc.ThreadStartResponse
		err    error
		want   CallState
	}{
		{"failed", start, rpc.ThreadStartResponse{}, &rpc.RPCError{Code: -32602, Message: "invalid directory"}, CallFailed},
		{"missing id", start, rpc.ThreadStartResponse{ApprovalPolicy: "never"}, nil, CallSucceeded},
		{"unrelated method", resume, rpc.ThreadResumeResponse{Thread: row("t1", 1), ApprovalPolicy: "never"}, nil, CallSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(tc.call.Method, func(context.Context, portCall) (any, error) { return tc.result, tc.err })
				p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "read-only"})
				p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "workspace-write"})
				p.owner.Submit(tc.call)
				v := settled(p)
				if done, ok := v.Call(tc.call.ID); !ok || done.State != tc.want {
					t.Fatalf("%s result %+v, want state %v", tc.call.Method, done, tc.want)
				}
				expectLocalDraftSandbox(t, v, "read-only")
				p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
				expectThreadSandbox(t, threadView(t, p, localThread), "workspace-write", "")
			})
		})
	}
}

func TestPanelForkInheritsSourceSandboxWithoutConsumingDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		turn := holdSandboxReply(p, methodTurnStart)
		p.handle("thread/fork", func(context.Context, portCall) (any, error) {
			return rpc.ThreadForkResponse{
				Thread: row("fork", 2), EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true},
			}, nil
		})
		p.owner.Submit(SetThreadSandbox{Thread: localThread, Mode: "read-only"})
		p.owner.Submit(SetThreadSandbox{Thread: ThreadKey{Endpoint: "local"}, Mode: "off"})
		tv, policy := sendToPanelThread(t, p, Call{
			ID: "fork", Endpoint: "local", Method: "thread/fork", Operation: true,
			Params: rpc.ThreadForkParams{ThreadID: localThread.Thread, LastTurnID: "turn-1"},
		})
		expectThreadSandbox(t, tv, "read-only", "workspace-write")
		if !tv.OuterSandbox {
			t.Fatal("the fork result lost the outer sandbox before the first turn was accepted")
		}
		turn <- answer{result: turnNote{Turn: liveTurn{ID: "first", Status: turnInProgress}}}
		tv = threadView(t, p, tv.Key)
		expectThreadSandbox(t, tv, "read-only", "")
		if tv.OuterSandbox || policy == nil || policy.Type != "readOnly" {
			t.Fatalf("fork outer sandbox %v, policy %+v; want unknown confinement and readOnly", tv.OuterSandbox, policy)
		}
		expectLocalDraftSandbox(t, settled(p), "off")
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		expectThreadSandbox(t, threadView(t, p, localThread), "read-only", "")
	})
}

func TestPlanAdvisorChildPatchAndWarningEventsReachTheView(t *testing.T) {
	w, d, key := openedSubscribed(t, 19)
	w.settle()
	th := d.threads[key.Thread]
	th.pending = append(th.pending, w.request(d, th))
	w.startTurn(d, th)
	w.startItem(d, th)
	turn, item := th.active.id, th.active.open.id
	plan := []rpc.TurnPlanStep{{Step: "read", Status: "completed"}, {Step: "write", Status: turnInProgress}}
	events := []struct {
		method string
		params any
	}{
		{"turn/plan/updated", rpc.TurnPlanUpdatedNotification{ThreadID: key.Thread, TurnID: turn, Plan: plan}},
		{"dalgona/turn/effort", rpc.TurnEffortNotification{ThreadID: key.Thread, TurnID: turn, Effort: "high"}},
		{"item/fileChange/patchUpdated", patchNote{TurnID: turn, ItemID: item, Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "+x", Additions: 1}}}},
		{"dalgona/advisor/note", rpc.AdvisorNoteNotification{ThreadID: key.Thread, Advisor: "critic", Severity: "warn", Note: "check the loop", Delivery: "inline"}},
		{"dalgona/thread/childSpawned", rpc.ChildSpawnedNotification{ThreadID: key.Thread, ChildID: "child-1", Cwd: "/work"}},
		{"dalgona/sandbox/chosen", rpc.SandboxChosenNotification{ThreadID: key.Thread, Cause: "missing", Choice: "dangerously_accept"}},
		{"warning", rpc.WarningNotification{Message: "invalid text: answer: too long", RequestID: th.pending[0], Reason: "too long", Field: "answer"}},
		{"warning", rpc.WarningNotification{Message: "disk almost full"}},
	}
	for _, e := range events {
		w.emit(d, key.Thread, e.method, e.params)
	}
	w.settle()
	w.verify()
	tv, _ := w.m.view().Thread(key)
	expectTurnAnnotations(t, tv.Turns[0], plan)
	expectThreadAnnotations(t, tv, Child{Thread: ThreadKey{Endpoint: key.Endpoint, Thread: "child-1"}, Cwd: "/work"})
}

func expectTurnAnnotations(t *testing.T, got TurnView, plan []rpc.TurnPlanStep) {
	t.Helper()
	if !slices.Equal(got.Plan, plan) || got.Effort != "high" || len(got.Items[0].Changes) != 1 || got.Items[0].Changes[0].Path != "a.go" {
		t.Fatalf("turn annotations %+v", got)
	}
}

func expectThreadAnnotations(t *testing.T, tv *ThreadView, child Child) {
	t.Helper()
	expectThreadSandbox(t, tv, "", "off")
	if len(tv.Notes) != 1 || tv.Notes[0].Note != "check the loop" || !slices.Equal(tv.Children, []Child{child}) || tv.Warning != "disk almost full" {
		t.Fatalf("thread annotations notes=%+v children=%+v warning=%q", tv.Notes, tv.Children, tv.Warning)
	}
	if warning := tv.Requests[0].Warning; warning == nil || warning.Field != "answer" || warning.Reason != "too long" {
		t.Fatalf("the answer warning is %+v", warning)
	}
}

func TestContentPagesAndReviewsFollowTheItemHeader(t *testing.T) {
	w, d, key := openedSubscribed(t, 23)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	w.deltas(d, th, "가나다 body")
	turn, item := th.active.id, th.active.open.id
	w.completeItem(d, th)
	w.emit(d, key.Thread, "dalgona/tool/judged", rpc.ToolJudgedNotification{ThreadID: key.Thread, TurnID: turn, ItemID: item, Verdict: "pass", Summary: "fine"})
	w.settle()
	tv, _ := w.m.view().Thread(key)
	got := tv.Turns[0].Items[0]
	page := ContentKey{Item: got.Key, ContentID: got.Header.Contents[0].ContentID}
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: page.ContentID})
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: "foreign"})
	w.settle()
	tv, _ = w.m.view().Thread(key)
	loaded, ok := tv.Content(page)
	if !ok || string(loaded.Data) != "가나다 body" || loaded.Next != loaded.Total || loaded.Err != nil {
		t.Fatalf("content page %+v (%v)", loaded, ok)
	}
	if foreign, _ := tv.Content(ContentKey{Item: page.Item, ContentID: "foreign"}); !errors.Is(foreign.Err, errUnknownContent) {
		t.Fatalf("a content id outside the header read %+v", foreign)
	}
	if review := tv.Turns[0].Items[0].Review; review == nil || review.Verdict != "pass" {
		t.Fatalf("item review %+v", review)
	}
	checkExactPageRelease(t, w, key, page)
}

func checkExactPageRelease(t *testing.T, w *modelWorld, key ThreadKey, page ContentKey) {
	t.Helper()
	outstanding := ContentKey{Item: page.Item, ContentID: page.ContentID, Offset: 3}
	w.handle(ReadContent{Thread: key, Item: outstanding.Item, ContentID: outstanding.ContentID, Offset: outstanding.Offset})
	w.handle(ReleaseContentPage{Thread: key, Key: page})
	tv, _ := w.m.view().Thread(key)
	if _, exists := tv.Content(page); exists {
		t.Fatal("the released page is still present")
	}
	if pending, exists := tv.Content(outstanding); !exists || !pending.Loading {
		t.Fatalf("releasing a page dropped a different in-flight read: %+v", pending)
	}
	w.settle()
	tv, _ = w.m.view().Thread(key)
	if other, exists := tv.Content(outstanding); !exists || string(other.Data) != "나다 body" {
		t.Fatalf("the other read did not complete: %+v", other)
	}
}

func fieldRef(item ItemView, field string) (rpc.ContentReference, bool) {
	at := slices.IndexFunc(item.Header.Contents, func(ref rpc.ContentReference) bool { return ref.Field == field })
	if at < 0 {
		return rpc.ContentReference{}, false
	}
	return item.Header.Contents[at], true
}

func onlyItem(t *testing.T, w *modelWorld, key ThreadKey) ItemView {
	t.Helper()
	tv, _ := w.m.view().Thread(key)
	if len(tv.Turns) != 1 || len(tv.Turns[0].Items) != 1 {
		t.Fatalf("%v shows turns %+v, want one turn with one item", key, tv.Turns)
	}
	return tv.Turns[0].Items[0]
}

func (w *modelWorld) spillPatch(d *fakeDaemon, key ThreadKey, turn, item string, changes []byte) rpc.ContentReference {
	ref := w.contentRef(rpc.ContentSource{Kind: "live", StreamID: d.stream}, "changes", "json", changes)
	body := fmt.Sprintf(`{"metadata":{"threadId":%q,"turnId":%q,"itemId":%q},"contents":[%s]}`, key.Thread, turn, item, mustJSON(w.t, ref))
	w.emitSpilled(d, key.Thread, "item/fileChange/patchUpdated", jsontext.Value(body))
	w.settle()
	return ref
}

func expectPagedDiff(t *testing.T, w *modelWorld, key ThreadKey, page ContentKey, changes []byte) {
	t.Helper()
	w.handle(ReadContent{Thread: key, Item: page.Item, ContentID: page.ContentID})
	w.settle()
	tv, _ := w.m.view().Thread(key)
	if loaded, ok := tv.Content(page); !ok || loaded.Err != nil || string(loaded.Data) != string(changes) {
		t.Fatalf("the spilled diff read %d bytes (%v, %v), want %d", len(loaded.Data), ok, loaded.Err, len(changes))
	}
}

func expectInlinePatch(t *testing.T, got ItemView) {
	t.Helper()
	if _, stale := fieldRef(got, "changes"); stale || len(got.Changes) != 1 || got.Changes[0].Path != "a.go" {
		t.Fatalf("a later inline patch left reference=%v and changes %+v", stale, got.Changes)
	}
}

func TestSpilledPatchKeepsItsDiffAsAPageableReferenceOnItsItem(t *testing.T) {
	w, d, key := openedSubscribed(t, 29)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	turn, open := th.active.id, th.active.open
	changes := []byte(`[{"path":"big.go","kind":"update","diff":"` + strings.Repeat("+x", 150<<10) + `","additions":1,"deletions":0}]`)
	ref := w.spillPatch(d, key, turn, open.id, changes)
	w.verify()
	got := onlyItem(t, w, key)
	if paged, ok := fieldRef(got, "changes"); !ok || paged != ref || len(got.Changes) != 0 {
		t.Fatalf("the item carries changes reference %+v (%v) and %d inline changes, want %+v and none", paged, ok, len(got.Changes), ref)
	}
	expectPagedDiff(t, w, key, ContentKey{Item: got.Key, ContentID: ref.ContentID}, changes)

	inline := patchNote{TurnID: turn, ItemID: open.id, Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "+y", Additions: 1}}}
	w.emit(d, key.Thread, "item/fileChange/patchUpdated", inline)
	w.settle()
	expectInlinePatch(t, onlyItem(t, w, key))

	again := w.spillPatch(d, key, turn, open.id, append(changes, ' '))
	if paged, _ := fieldRef(onlyItem(t, w, key), "changes"); paged != again || len(onlyItem(t, w, key).Changes) != 0 {
		t.Fatalf("a later spilled patch shows %+v, want %+v and no inline changes", paged, again)
	}

	open.done, th.active.open = true, nil
	final := w.header(rpc.ContentSource{Kind: "live", StreamID: d.stream}, open)
	authoritative := w.contentRef(rpc.ContentSource{Kind: "live", StreamID: d.stream}, "changes", "json", []byte(`[]`))
	final.Contents = append(final.Contents, authoritative)
	w.emit(d, key.Thread, "item/completed", itemNote{TurnID: turn, Item: final})
	w.settle()
	if paged, _ := fieldRef(onlyItem(t, w, key), "changes"); paged != authoritative {
		t.Fatalf("after completion the item pages %+v, want the authoritative %+v", paged, authoritative)
	}
}

func TestSpilledParamsWithoutMetadataBreakTheStreamInsteadOfApplying(t *testing.T) {
	w, d, key := openedSubscribed(t, 31)
	w.settle()
	th := d.threads[key.Thread]
	w.startTurn(d, th)
	w.startItem(d, th)
	w.deliverOutbox(d)
	raw := mustJSON(t, patchNote{TurnID: th.active.id, ItemID: th.active.open.id, Changes: []rpc.FileChange{{Path: "a.go"}}})
	w.emitSpilled(d, key.Thread, "item/fileChange/patchUpdated", raw)
	w.deliverOutbox(d)
	w.pumpCalls()
	tv, _ := w.m.view().Thread(key)
	if w.resyncs != 1 || len(tv.Turns) != 1 || len(tv.Turns[0].Items) != 1 || len(tv.Turns[0].Items[0].Changes) != 0 {
		t.Fatalf("a body that is not {metadata, contents} caused %d resyncs and turns %+v", w.resyncs, tv.Turns)
	}
}

func TestRetryWaitShowsItsRemainingTimeUntilAZeroWaitClearsIt(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		openStreaming(p, localThread, "busy")
		link := p.link("local")
		wait := func(remaining string) TurnView {
			t.Helper()
			p.event(link, "t1", methodRetryWait, jsontext.Value(`{"threadId":"t1","turnId":"turn-1","remainingMs":`+remaining+`}`))
			tv := threadView(t, p, localThread)
			if len(tv.Turns) != 1 || tv.Turns[0].ID != "turn-1" {
				t.Fatalf("after remainingMs %s the thread shows turns %+v, want only turn-1", remaining, tv.Turns)
			}
			return tv.Turns[0]
		}
		time.Sleep(3 * time.Second)
		sent := time.Now()
		if turn := wait("90500"); turn.RetryWait != 90*time.Second+500*time.Millisecond || !turn.RetryWaitAt.Equal(sent) {
			t.Fatalf("a 90500 ms wait reads %v from %v, want 1m30.5s from %v", turn.RetryWait, turn.RetryWaitAt, sent)
		}
		if turn := wait("0"); turn.RetryWait != 0 || !turn.RetryWaitAt.IsZero() {
			t.Fatalf("a zero wait left %v from %v, want no wait", turn.RetryWait, turn.RetryWaitAt)
		}
		expectResyncs(t, p, "well-formed waits", 0)
		p.event(link, "t1", methodRetryWait, jsontext.Value(`{"threadId":"t1","turnId":"turn-1","remainingMs":"soon"}`))
		expectResyncs(t, p, "a wait that is not a number", 1)
	})
}
