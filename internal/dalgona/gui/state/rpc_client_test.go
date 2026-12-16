package state

import (
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestTypedCallBuilders(t *testing.T) {
	t.Parallel()
	const ep = client.EndpointID("local")
	cases := []struct {
		id     CallID
		call   Call
		method string
		op     bool
	}{
		{"preset-list", PresetListCall("preset-list", ep, rpc.PresetListParams{ThreadID: "t1"}), rpc.MethodPresetList, false},
		{"preset-set", PresetSetCall("preset-set", ep, rpc.PresetSetParams{ThreadID: "t1", Name: "balanced", Scope: rpc.PresetScopeThread}), rpc.MethodPresetSet, false},
		{"role-set", RoleSetCall("role-set", ep, rpc.RoleSetParams{ThreadID: "t1", Scope: rpc.PresetScopeThread, Role: rpc.PresetRoleAdvisor, Model: "claude-opus-4"}), rpc.MethodRoleSet, false},
		{"usage-read", UsageReadCall("usage-read", ep, rpc.UsageReadParams{ThreadID: "t1", Refresh: true}), rpc.MethodUsageRead, false},
		{"flow-query", FlowQueryCall("flow-query", ep, rpc.FlowQueryParams{ThreadID: "t1"}), rpc.MethodFlowQuery, false},
		{"symbol-search", SymbolSearchCall("symbol-search", ep, rpc.SymbolSearchParams{Query: "Parse"}), rpc.MethodSymbolSearch, false},
		{"btw-ask", BtwAskCall("btw-ask", ep, rpc.BtwAskParams{ThreadID: "t1", Question: "why?"}), rpc.MethodBtwAsk, false},
		{"undo-files", UndoFilesCall("undo-files", ep, rpc.UndoFilesParams{ThreadID: "t1", DryRun: true}), rpc.MethodUndoFiles, false},
		{"handoff", HandoffCall("handoff", ep, rpc.HandoffParams{ThreadID: "t1", Goal: "ship"}), rpc.MethodHandoff, false},
		{"topology-read", TopologyReadCall("topology-read", ep, rpc.TopologyReadParams{ThreadID: "t1"}), rpc.MethodTopologyRead, false},
		{"recipe-run", RecipeRunCall("recipe-run", ep, rpc.RecipeRunParams{ThreadID: "t1", Target: "boost", Prompt: "fix tests"}), rpc.MethodRecipeRun, true},
		{"thread-export", ThreadExportCall("thread-export", ep, rpc.ThreadExportParams{ThreadID: "t1", Format: "markdown"}), rpc.MethodThreadExport, false},
		{"bug-bundle", BugBundleCall("bug-bundle", ep, rpc.BugBundleParams{ThreadID: "t1"}), rpc.MethodBugBundle, false},
		{"lsp-query", LSPQueryCall("lsp-query", ep, rpc.LSPQueryParams{Op: "hover", Path: "a.go", Line: 1}), rpc.MethodLSPQuery, false},
	}
	for _, tc := range cases {
		if tc.call.ID != tc.id || tc.call.Endpoint != ep || tc.call.Method != tc.method || tc.call.Params == nil || tc.call.Operation != tc.op {
			t.Fatalf("%s = %+v, want id=%q endpoint=%q method=%q op=%v", tc.id, tc.call, tc.id, ep, tc.method, tc.op)
		}
	}
}

func TestDecodePresetListAndSetResults(t *testing.T) {
	t.Parallel()
	raw := mustMarshalRPC(t, rpc.PresetListResult{
		Active: "deep", Scope: rpc.PresetScopeThread, GlobalActive: "balanced",
		ThreadPreset: "deep", Advisor: "claude-opus-4",
		Presets: []rpc.PresetItem{
			{Name: "deep", Default: "claude-opus-4", Slow: "o3", Smol: "claude-haiku-4", Advisor: "claude-opus-4", Active: true, Builtin: true},
		},
		Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "claude-opus-4", Effort: "high", Scope: rpc.PresetScopeThread},
		},
	})
	gotPreset, err := DecodePresetListResult(raw)
	if err != nil || gotPreset.Active != "deep" || gotPreset.Scope != rpc.PresetScopeThread || len(gotPreset.Roles) != 1 {
		t.Fatalf("DecodePresetListResult = %+v, %v", gotPreset, err)
	}
	gotSet, err := DecodePresetSetResult(raw)
	if err != nil || gotSet.ThreadPreset != "deep" || gotSet.GlobalActive != "balanced" {
		t.Fatalf("DecodePresetSetResult = %+v, %v", gotSet, err)
	}
}

func TestDecodeRoleSetAndRecipeRunResults(t *testing.T) {
	t.Parallel()
	roleRaw := mustMarshalRPC(t, rpc.RoleSetResult{
		Scope: rpc.PresetScopeThread, ThreadID: "t1", Role: rpc.PresetRoleSmol,
		Model: "claude-haiku-4", Effort: "low", Active: "deep",
	})
	gotRole, err := DecodeRoleSetResult(roleRaw)
	if err != nil || gotRole.Role != rpc.PresetRoleSmol || gotRole.Model != "claude-haiku-4" {
		t.Fatalf("DecodeRoleSetResult = %+v, %v", gotRole, err)
	}
	runRaw := mustMarshalRPC(t, rpc.RecipeRunResult{
		RunID: "run-1", ThreadID: "t1", Target: "boost", Status: rpc.RecipeRunStatusStarted,
	})
	gotRun, err := DecodeRecipeRunResult(runRaw)
	if err != nil || gotRun.RunID != "run-1" || gotRun.Target != "boost" {
		t.Fatalf("DecodeRecipeRunResult = %+v, %v", gotRun, err)
	}
	if _, err := DecodeRecipeRunResult(nil); !errors.Is(err, errEmptyResult) {
		t.Fatalf("empty DecodeRecipeRunResult err = %v, want %v", err, errEmptyResult)
	}
}

func TestDecodeTopologyUpdatedIsStrictlyFlat(t *testing.T) {
	t.Parallel()
	payload := rpc.TopologyPayload{
		Recipe: "boost", ActiveCount: 1, DoneCount: 1,
		D2Source: "direction: right\nplan -> build\n",
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", Role: "slow", State: "done", DurationMs: 800},
			{ID: "build", Label: "Builder", Role: "default", State: "working", Needs: []string{"plan"}},
		},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	}
	flatRaw := mustMarshalRPC(t, rpc.TopologyUpdatedNotification{ThreadID: "t1", TopologyPayload: payload})
	got, err := DecodeTopologyUpdated(flatRaw)
	if err != nil || got.Recipe != "boost" || len(got.Nodes) != 2 || len(got.Edges) != 1 {
		t.Fatalf("DecodeTopologyUpdated(flat) = %+v, %v", got, err)
	}
	legacyNested := jsontext.Value(`{"threadId":"t1","topology":{"recipe":"boost","activeCount":2,"nodes":[{"id":"n1","label":"Legacy","state":"working"}]}}`)
	nestedGot, err := DecodeTopologyUpdated(legacyNested)
	if err != nil || nestedGot.Recipe != "" || len(nestedGot.Nodes) != 0 || nestedGot.ActiveCount != 0 {
		t.Fatalf("legacy nested topology must not populate flat fields: got=%+v err=%v", nestedGot, err)
	}
}

func TestProjectionAppliesFlatTopologyNotification(t *testing.T) {
	t.Parallel()
	payload := rpc.TopologyPayload{
		Recipe: "boost", ActiveCount: 1,
		Nodes: []rpc.TopologyNode{{ID: "build", Label: "Builder", State: "working", Needs: []string{"plan"}}},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	}
	flatRaw := mustMarshalRPC(t, rpc.TopologyUpdatedNotification{ThreadID: "t1", TopologyPayload: payload})
	p := newProjection(rpc.HistorySnapshot{HistoryID: "h1", PathRevision: "r1", StreamID: "s1", Thread: rpc.Thread{ID: "t1"}}, 1)
	if err := p.apply(envelope{first: 2, last: 2, thread: "t1", method: rpc.MethodTopologyUpdated, params: flatRaw}); err != nil {
		t.Fatalf("projection apply topology: %v", err)
	}
	if p.topology == nil || p.topology.Recipe != "boost" || len(p.topology.Nodes) != 1 {
		t.Fatalf("projection topology = %+v", p.topology)
	}
}

func mustMarshalRPC(t *testing.T, v rpc.Encoder) jsontext.Value {
	t.Helper()
	raw, err := rpc.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMachineAppliesDirectFlatTopologyNotification(t *testing.T) {
	t.Parallel()
	m := newMachine()
	ep := m.endpoint("local")
	ep.live = true
	ep.link = client.Link{Endpoint: "local", Generation: 1}
	ts := &threadState{
		key:  ThreadKey{Endpoint: "local", Thread: "t1"},
		proj: newProjection(rpc.HistorySnapshot{HistoryID: "h1", PathRevision: "r1", StreamID: "s1", Thread: rpc.Thread{ID: "t1"}}, 1),
	}
	ep.threads["t1"] = ts
	payload := rpc.TopologyPayload{
		Recipe:      "swarm",
		ActiveCount: 2,
		Nodes:       []rpc.TopologyNode{{ID: "a", Label: "Worker A", State: "working"}},
		Edges:       []rpc.TopologyEdge{},
	}
	raw, err := rpc.Marshal(rpc.TopologyUpdatedNotification{ThreadID: "t1", TopologyPayload: payload})
	if err != nil {
		t.Fatal(err)
	}
	m.notified(notifyMsg{link: ep.link, method: rpc.MethodTopologyUpdated, params: raw})
	v := m.view()
	tv, ok := v.Thread(ts.key)
	if !ok || tv.Topology == nil || tv.Topology.Recipe != "swarm" || len(tv.Topology.Nodes) != 1 {
		t.Fatalf("ThreadView.Topology = %+v (ok=%v)", tv, ok)
	}
}
