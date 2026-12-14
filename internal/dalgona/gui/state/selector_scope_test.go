package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type panelModelEdit struct{}

func (panelModelEdit) SelectorSetting() string { return "model" }

func TestPanelAndQuickModelWritesDispatchInSubmitOrder(t *testing.T) {
	for _, panelFirst := range []bool{true, false} {
		m, ep := selectorMachine()
		panel := Call{ID: "panel", Endpoint: ep.id, Method: "config/batchWrite", Params: panelModelEdit{}, Operation: true}
		quick := approvalWrite("quick")
		quick.Selector.Setting = "model"
		first, last := panel, quick
		if !panelFirst {
			first, last = quick, panel
		}
		first.apply(m)
		last.apply(m)
		checkModelWrites(t, m, first, last)
		for _, e := range m.takeEffects() {
			if read, ok := e.(callEffect); ok && read.method == methodConfigRead {
				m.resume(resultMsg{endpoint: ep.id, ticket: read.ticket, raw: mustMarshalRPC(t, rpc.ConfigReadResponse{Config: rpc.ConfigValues{Model: string(last.ID)}})})
			}
		}
		if got := ep.shared.config.Model; got != string(last.ID) {
			t.Errorf("model after %s then %s = %q", first.ID, last.ID, got)
		}
	}
}

func checkModelWrites(t *testing.T, m *machine, writes ...Call) {
	t.Helper()
	for _, want := range writes {
		effects := m.takeEffects()
		if len(effects) != 1 {
			t.Fatalf("expected only %s before its reply, got %v", want.ID, effects)
		}
		write, ok := effects[0].(callEffect)
		if !ok || write.method != want.Method || write.params != want.Params {
			t.Fatalf("expected %s, got %+v", want.ID, effects[0])
		}
		m.resume(resultMsg{endpoint: want.Endpoint, ticket: write.ticket, raw: []byte(`{"status":"ok"}`)})
	}
}

func TestDismissedPanelCannotLeaveSharedModelStale(t *testing.T) {
	for _, queued := range []bool{false, true} {
		m, ep := selectorMachine()
		first := approvalWrite("first")
		first.Selector.Setting = "model"
		if queued {
			first.apply(m)
		}
		save := Call{ID: "w2-panel", Endpoint: ep.id, Method: "config/batchWrite", Params: panelModelEdit{}, Operation: true}
		save.apply(m)
		CancelCall{ID: save.ID}.apply(m)
		if queued {
			m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[first.ID].ticket})
		}
		m.resume(resultMsg{endpoint: ep.id, ticket: m.slots[save.ID].ticket, raw: []byte(`{"status":"ok"}`)})
		for _, e := range m.takeEffects() {
			if c, ok := e.(callEffect); ok && c.method == methodConfigRead {
				m.resume(resultMsg{endpoint: ep.id, ticket: c.ticket, raw: mustMarshalRPC(t, rpc.ConfigReadResponse{Config: rpc.ConfigValues{Model: "tiny", ModelReasoningEffort: "low"}})})
			}
		}
		if got := ep.shared.config; got.Model != "tiny" || got.ModelReasoningEffort != "low" {
			t.Errorf("dismissed panel left model %q effort %q, queued=%v", got.Model, got.ModelReasoningEffort, queued)
		}
	}
}

func TestPresetAndDefaultRoleCannotRaceAcrossWindows(t *testing.T) {
	for _, reset := range []bool{false, true} {
		for _, reverse := range []bool{false, true} {
			for _, reject := range []bool{false, true} {
				checkThreadChoices(t, reset, reverse, reject)
			}
		}
	}
}

func checkThreadChoices(t *testing.T, reset, reverse, reject bool) {
	t.Helper()
	m, ep := selectorMachine()
	preset := PresetSetCall("w2-preset", ep.id, rpc.PresetSetParams{ThreadID: localThread.Thread, Scope: rpc.PresetScopeThread, Reset: reset})
	role := effortWrite("low")
	first, last := preset, role
	if reverse {
		first, last = last, first
	}
	first.apply(m)
	last.apply(m)
	if len(m.takeEffects()) != 1 {
		t.Fatal("preset and default role dispatched concurrently on one thread")
	}
	replies := map[CallID]resultMsg{
		preset.ID: {endpoint: ep.id, raw: mustMarshalRPC(t, rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Model: "preset", Effort: "high"}}})},
		role.ID:   {endpoint: ep.id, raw: mustMarshalRPC(t, rpc.RoleSetResult{ThreadID: localThread.Thread, Model: "role", Effort: "low"})},
	}
	r := replies[first.ID]
	r.ticket = m.slots[first.ID].ticket
	m.resume(r)
	if got := m.meta[localThread].model; got != "" {
		t.Fatalf("superseded reply displayed %q", got)
	}
	r = replies[last.ID]
	r.ticket = m.slots[last.ID].ticket
	winner := last.ID
	if reject {
		r.err = &rpc.RPCError{Message: "refused"}
		winner = first.ID
	}
	m.resume(r)
	want := map[CallID]string{preset.ID: "preset", role.ID: "role"}
	if got := m.meta[localThread].model; got != want[winner] {
		t.Fatalf("last committed model = %q, want %q", got, want[winner])
	}
}

func TestPresetDoesNotBlockAnotherThreadsRole(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		m, ep := selectorMachine()
		other := ThreadKey{Endpoint: ep.id, Thread: "second"}
		preset := PresetSetCall("w2-preset", ep.id, rpc.PresetSetParams{ThreadID: other.Thread, Scope: rpc.PresetScopeThread, Name: "deep"})
		role := effortWrite("low")
		preset.apply(m)
		role.apply(m)
		if len(m.takeEffects()) != 2 {
			t.Fatal("unrelated thread blocked by preset")
		}
		a := resultMsg{endpoint: ep.id, ticket: m.slots[preset.ID].ticket, raw: mustMarshalRPC(t, rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Effort: "high"}}})}
		b := resultMsg{endpoint: ep.id, ticket: m.slots[role.ID].ticket, raw: mustMarshalRPC(t, rpc.RoleSetResult{ThreadID: localThread.Thread, Effort: "low"})}
		if reverse {
			a, b = b, a
		}
		m.resume(a)
		m.resume(b)
		if m.meta[other].effort != "high" || m.meta[localThread].effort != "low" {
			t.Fatalf("cross-thread effort leak: %v", m.meta)
		}
	}
}
