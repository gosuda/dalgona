package state

import (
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
	}{
		{"preset-list", PresetListCall("preset-list", ep, rpc.PresetListParams{ThreadID: "t1"}), rpc.MethodPresetList},
		{"preset-set", PresetSetCall("preset-set", ep, rpc.PresetSetParams{ThreadID: "t1", Name: "balanced"}), rpc.MethodPresetSet},
		{"usage-read", UsageReadCall("usage-read", ep, rpc.UsageReadParams{ThreadID: "t1", Refresh: true}), rpc.MethodUsageRead},
		{"flow-query", FlowQueryCall("flow-query", ep, rpc.FlowQueryParams{ThreadID: "t1"}), rpc.MethodFlowQuery},
		{"symbol-search", SymbolSearchCall("symbol-search", ep, rpc.SymbolSearchParams{Query: "Parse"}), rpc.MethodSymbolSearch},
		{"btw-ask", BtwAskCall("btw-ask", ep, rpc.BtwAskParams{ThreadID: "t1", Question: "why?"}), rpc.MethodBtwAsk},
		{"undo-files", UndoFilesCall("undo-files", ep, rpc.UndoFilesParams{ThreadID: "t1", DryRun: true}), rpc.MethodUndoFiles},
		{"handoff", HandoffCall("handoff", ep, rpc.HandoffParams{ThreadID: "t1", Goal: "ship"}), rpc.MethodHandoff},
		{"topology-read", TopologyReadCall("topology-read", ep, rpc.TopologyReadParams{ThreadID: "t1"}), rpc.MethodTopologyRead},
		{"thread-export", ThreadExportCall("thread-export", ep, rpc.ThreadExportParams{ThreadID: "t1", Format: "markdown"}), rpc.MethodThreadExport},
		{"bug-bundle", BugBundleCall("bug-bundle", ep, rpc.BugBundleParams{ThreadID: "t1"}), rpc.MethodBugBundle},
		{"lsp-query", LSPQueryCall("lsp-query", ep, rpc.LSPQueryParams{Op: "hover", Path: "a.go", Line: 1}), rpc.MethodLSPQuery},
	}
	for _, tc := range cases {
		if tc.call.ID != tc.id || tc.call.Endpoint != ep || tc.call.Method != tc.method || tc.call.Params == nil {
			t.Fatalf("%s = %+v, want id=%q endpoint=%q method=%q", tc.id, tc.call, tc.id, ep, tc.method)
		}
	}
}
