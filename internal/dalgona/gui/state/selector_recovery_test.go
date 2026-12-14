package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func selectorMachine() (*machine, *endpointState) {
	m := newMachine()
	ep := m.endpoint("local")
	ep.live, ep.phase = true, client.PhaseConnected
	ep.link = client.Link{Endpoint: ep.id, Generation: 1}
	return m, ep
}

func approvalWrite(value string) Call {
	return Call{ID: CallID(value), Endpoint: "local", Method: "config/batchWrite", Params: value, Selector: &SelectorWrite{Draft: DraftKey{Window: "w1", Endpoint: "local"}, Setting: "approval", Done: make(chan error, 1)}}
}

func TestFailedReplacementKeepsCommittedSelector(t *testing.T) {
	t.Run("approval", func(t *testing.T) {
		m, ep := selectorMachine()
		ep.shared.config.ApprovalPolicy = "ask"
		first, last := approvalWrite("yolo"), approvalWrite("ask")
		first.apply(m)
		last.apply(m)
		m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[first.ID].ticket})
		m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[last.ID].ticket, err: &rpc.RPCError{Message: "refused"}})
		for _, e := range m.takeEffects() {
			if c, ok := e.(callEffect); ok && c.method == methodConfigRead {
				m.resume(resultMsg{endpoint: ep.id, ticket: c.ticket, raw: []byte(`{"config":{"approval_policy":"yolo"}}`)})
			}
		}
		if got := ep.shared.config.ApprovalPolicy; got != "yolo" {
			t.Fatalf("approval after rejected ask = %q, endpoint holds yolo", got)
		}
		if err := <-last.Selector.Done; err == nil {
			t.Fatal("missing rejection")
		}
	})
	t.Run("role", checkFailedRoleReplacement)
}

func checkFailedRoleReplacement(t *testing.T) {
	m, ep := selectorMachine()
	ts := &threadState{key: localThread, opening: m.next()}
	ep.threads[localThread.Thread] = ts
	m.calls[ts.opening] = openCall{}
	first, last := effortWrite("high"), effortWrite("low")
	first.apply(m)
	last.apply(m)
	raw, err := rpc.Marshal(rpc.RoleSetResult{ThreadID: localThread.Thread, Role: rpc.PresetRoleDefault, Scope: rpc.PresetScopeThread, Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[first.ID].ticket, raw: raw})
	if m.meta[localThread].effort != "" {
		t.Fatal("displayed superseded effort before settlement")
	}
	m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[last.ID].ticket, err: &rpc.RPCError{Message: "refused"}})
	open, _ := m.calls[ts.opening].(openCall)
	if got := m.meta[localThread].effort; got != "high" || !open.roleWritten {
		t.Fatalf("committed effort = %q, protected from history = %v", got, open.roleWritten)
	}
}

func TestPanelDefaultRoleReplacesQueuedEffort(t *testing.T) {
	m, ep := selectorMachine()
	first, second, last := effortWrite("high"), effortWrite("medium"), effortWrite("low")
	last.Selector = nil
	first.apply(m)
	second.apply(m)
	last.apply(m)
	if effects := m.takeEffects(); len(effects) != 1 {
		t.Fatalf("panel raced first role write: %v", effects)
	}
	m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[first.ID].ticket})
	effects := m.takeEffects()
	if len(effects) != 1 {
		t.Fatalf("expected only panel save after first role write: %v", effects)
	}
	call, ok := effects[0].(callEffect)
	if !ok || call.params != last.Params {
		t.Fatalf("queued effort undid panel choice: %v", effects)
	}
}

func TestDisconnectReleasesBackloggedSelector(t *testing.T) {
	m, ep := selectorMachine()
	for range workerLimit {
		m.call(ep, releaseCall{}, methodModelList, struct{}{})
	}
	first, last := approvalWrite("yolo"), approvalWrite("ask")
	first.apply(m)
	last.apply(m)
	m.phase(client.PhaseChange{Link: ep.link, Phase: client.PhaseOffline})
	requireDisconnected(t, first, last)
	for _, e := range m.takeEffects() {
		if c, ok := e.(callEffect); ok {
			m.resume(resultMsg{endpoint: ep.id, ticket: c.ticket, err: client.ErrStaleLink})
		}
	}
	m.phase(client.PhaseChange{Link: client.Link{Endpoint: ep.id, Generation: 2}, Phase: client.PhaseConnected})
	fresh := approvalWrite("auto")
	fresh.apply(m)
	for _, e := range m.takeEffects() {
		if c, ok := e.(callEffect); ok && c.params == "auto" {
			return
		}
	}
	t.Fatal("fresh approval blocked after reconnect")
}

func requireDisconnected(t *testing.T, calls ...Call) {
	t.Helper()
	for _, call := range calls {
		select {
		case err := <-call.Selector.Done:
			if err == nil {
				t.Error("disconnect reported success")
			}
		default:
			t.Errorf("disconnected %s still pending", call.ID)
		}
	}
}
