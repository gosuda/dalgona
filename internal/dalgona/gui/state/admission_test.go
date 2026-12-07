package state

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func callsOn(p *fakePort, method string, endpoint client.EndpointID) []portCall {
	return slices.DeleteFunc(p.calls(method), func(c portCall) bool { return c.link.Endpoint != endpoint })
}

func mutationStates(v *View) map[MutationState]int {
	out := map[MutationState]int{}
	for _, mu := range v.Mutations() {
		out[mu.State]++
	}
	return out
}

func opensOf(p *fakePort, thread string) int {
	n := 0
	for _, call := range p.calls(methodOpen) {
		if call.params.(openParams).ThreadID == thread {
			n++
		}
	}
	return n
}

func expectSteerRefused(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	refusal := []string{"No turn is running to steer; send the message instead"}
	if got := noticeTexts(v); len(p.calls(methodTurnSteer)) != 0 || len(v.Mutations()) != 0 || !slices.Equal(got, refusal) || v.Draft(localDraft).Text != "go left" {
		t.Fatalf("a steer without a running turn sent %d calls, showed %q, and left draft %q; want none, %q, and the draft kept", len(p.calls(methodTurnSteer)), got, v.Draft(localDraft).Text, refusal)
	}
}

func expectSteerParams(t *testing.T, steer portCall) {
	t.Helper()
	params := steer.params.(rpc.TurnSteerParams)
	if params.ThreadID != "t1" || params.ExpectedTurnID != "turn-1" || len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != "go left" {
		t.Fatalf("turn/steer carried %+v, want thread t1, expected turn turn-1, and the text go left", params)
	}
}

func TestSteerTargetsTheRunningTurnAndIsRefusedWithoutOne(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) { return map[string]string{"turnId": "turn-1"}, nil })
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "go left", Revision: 1}})
		expectSteerRefused(t, p)
		p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-1", Status: turnInProgress}})
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "go left", Revision: 1}})
		v := settled(p)
		steers := p.calls(methodTurnSteer)
		if !oneReceipted(steers) || len(p.calls(methodTurnStart)) != 0 {
			t.Fatalf("a steer sent turn/steer %+v and %d turn/start calls, want one receipted steer", steers, len(p.calls(methodTurnStart)))
		}
		expectSteerParams(t, steers[0])
		if !v.Draft(localDraft).empty() || len(v.Mutations()) != 0 {
			t.Fatalf("an accepted steer left draft %+v and mutations %+v", v.Draft(localDraft), v.Mutations())
		}
	})
}

func holdLocalTurns(release <-chan struct{}, running *atomic.Int32) func(context.Context, portCall) (any, error) {
	return func(ctx context.Context, call portCall) (any, error) {
		if call.link.Endpoint != "local" {
			return turnStarted(ctx, call)
		}
		running.Add(1)
		defer running.Add(-1)
		select {
		case <-release:
			return turnStarted(ctx, call)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func sendSixtyFour(t *testing.T, p *fakePort, running *atomic.Int32) {
	t.Helper()
	for i := 1; i <= 64; i++ {
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: fmt.Sprintf("m%d", i), Revision: uint64(i)}})
		synctest.Wait()
	}
	v := settled(p)
	if got := mutationStates(v); got[MutationDispatched] != 16 || got[MutationWaiting] != 48 || len(v.Mutations()) != 64 || running.Load() != 16 || len(v.Notices()) != 0 {
		t.Fatalf("64 sends left states %v with %d calls running and notices %q, want 16 dispatched, 48 waiting, 16 running, none", got, running.Load(), noticeTexts(v))
	}
}

func expectLocalBusy(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	busy := []string{"local has 64 unfinished actions; wait for them or resolve them first"}
	if got := noticeTexts(v); !slices.Equal(got, busy) || v.Notices()[0].Endpoint != "local" || len(v.Mutations()) != 64 || v.Draft(localDraft).Text != "m65" {
		t.Fatalf("the 65th send showed %+v with %d pending and draft %q, want %q on local, 64, and the draft kept", v.Notices(), len(v.Mutations()), v.Draft(localDraft).Text, busy)
	}
}

func expectOnlyBoxFlows(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	if sent, held := len(callsOn(p, methodTurnStart, "box")), len(callsOn(p, methodTurnStart, "local")); sent != 1 || held != 16 || opensOf(p, "t2") != 0 || len(v.Notices()) != 1 {
		t.Fatalf("with local full: box sent %d, local sent %d, t2 opened %d times, notices %q; want 1, 16, 0, and no new notice", sent, held, opensOf(p, "t2"), noticeTexts(v))
	}
}

func TestSixtyFourActionsPendPerEndpointAndSixteenCallsRunAtOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		release := make(chan struct{})
		var running atomic.Int32
		p.handle(methodTurnStart, holdLocalTurns(release, &running))
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: box.thread()})
		synctest.Wait()
		sendSixtyFour(t, p, &running)
		last := Send{Key: localDraft, Draft: Draft{Text: "m65", Revision: 65}}
		p.owner.Submit(last)
		expectLocalBusy(t, p)
		p.owner.Submit(Send{Key: box, Draft: Draft{Text: "other endpoint", Revision: 1}})
		p.owner.Submit(OpenView{Window: "w1", Thread: ThreadKey{Endpoint: "local", Thread: "t2"}})
		expectOnlyBoxFlows(t, p)
		release <- struct{}{}
		v := settled(p)
		if sent := len(callsOn(p, methodTurnStart, "local")); sent != 17 || running.Load() != 16 || opensOf(p, "t2") != 1 || len(v.Mutations()) != 63 {
			t.Fatalf("after one call finished: %d sends, %d running, t2 opened %d times, %d pending; want 17, 16, 1, 63", sent, running.Load(), opensOf(p, "t2"), len(v.Mutations()))
		}
		p.owner.Submit(last)
		v = settled(p)
		if len(v.Mutations()) != 64 || !v.Draft(localDraft).empty() || running.Load() != 16 {
			t.Fatalf("a send into the freed place left %d pending, draft %q, %d running", len(v.Mutations()), v.Draft(localDraft).Text, running.Load())
		}
	})
}

func expectReceiptReads(t *testing.T, p *fakePort, operation map[client.EndpointID]string, step string, want ...client.EndpointID) {
	t.Helper()
	synctest.Wait()
	reads := p.calls(methodOperationRead)
	got := make([]client.EndpointID, 0, len(reads))
	for _, read := range reads {
		got = append(got, read.link.Endpoint)
		if id := read.params.(operationParams).OperationID; id != operation[read.link.Endpoint] {
			t.Fatalf("%s: %s was asked for receipt %s, want only its own %s", step, read.link.Endpoint, id, operation[read.link.Endpoint])
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: receipts were read through %v, want %v", step, got, want)
	}
}

func sentOperations(t *testing.T, p *fakePort) map[client.EndpointID]string {
	t.Helper()
	operation := map[client.EndpointID]string{}
	for _, call := range p.calls(methodTurnStart) {
		operation[call.link.Endpoint] = call.op.OperationID
	}
	if len(operation) != 2 || operation["local"] == "" || operation["box"] == "" || operation["local"] == operation["box"] {
		t.Fatalf("the two sends carried operations %v, want one distinct operation on each endpoint", operation)
	}
	return operation
}

func TestReconciliationReadsEachReceiptOnlyThroughItsOwningEndpoint(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.handle(methodTurnStart, untilLost)
		p.handle(methodOperationRead, func(context.Context, portCall) (any, error) {
			return rpc.OperationRecord{State: "running", Method: methodTurnStart}, nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: box.thread()})
		synctest.Wait()
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "to local", Revision: 1}})
		p.owner.Submit(Send{Key: box, Draft: Draft{Text: "to box", Revision: 1}})
		synctest.Wait()
		operation := sentOperations(t, p)
		p.lose("local", client.PhaseReconnecting)
		p.lose("box", client.PhaseReconnecting)
		if got := mutationStates(settled(p)); got[MutationUnknown] != 2 {
			t.Fatalf("after both losses the mutations are %v, want two unknown", got)
		}
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		expectReceiptReads(t, p, operation, "local reconnected", "local")
		p.owner.Submit(Check{OperationID: operation["box"]})
		expectReceiptReads(t, p, operation, "box checked while it is away", "local")
		if err := p.Connect("box"); err != nil {
			t.Fatal(err)
		}
		expectReceiptReads(t, p, operation, "box reconnected", "local", "box")
		p.owner.Submit(Check{OperationID: operation["local"]})
		expectReceiptReads(t, p, operation, "local checked", "local", "box", "local")
		if len(p.calls(methodTurnStart)) != 2 {
			t.Fatalf("reconciliation sent %d turn/start calls, want the first two only", len(p.calls(methodTurnStart)))
		}
	})
}
