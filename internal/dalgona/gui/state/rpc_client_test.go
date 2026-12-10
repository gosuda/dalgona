package state

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

type stubRPCCaller struct {
	methods []string
	answers map[string]any
	failOn  string
}

func (s *stubRPCCaller) Call(_ context.Context, _ client.Link, method string, params, result any) error {
	s.methods = append(s.methods, method)
	if _, err := json.Marshal(params); err != nil {
		return err
	}
	if s.failOn == method {
		return errors.New("boom")
	}
	ans, ok := s.answers[method]
	if !ok {
		return errors.New("unexpected method: " + method)
	}
	raw, err := json.Marshal(ans)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func TestRPCClientCoversAllTwelveEndpoints(t *testing.T) {
	stub := &stubRPCCaller{answers: map[string]any{
		rpc.MethodPresetList:   rpc.PresetListResult{Active: "balanced", Presets: []rpc.PresetItem{{Name: "balanced", Default: "claude-sonnet-4", Active: true}}},
		rpc.MethodPresetSet:    struct{}{},
		rpc.MethodUsageRead:    rpc.UsageReadResult{ReservePct: 18, TotalCostUSD: "1.42", ThreadCostUSD: "0.35"},
		rpc.MethodFlowQuery:    rpc.FlowQueryResult{Symbols: []string{"Parse"}, Untouched: []rpc.FlowCaller{{Path: "a.go", Line: 12, Symbol: "Parse"}}},
		rpc.MethodSymbolSearch: rpc.SymbolSearchResult{Symbols: []rpc.SymbolMatch{{Name: "Parse", Kind: "func", Path: "a.go", Line: 10, EndLine: 20}}},
		rpc.MethodBtwAsk:       rpc.BtwAskResult{Answer: "42", Model: "claude-sonnet-4"},
		rpc.MethodUndoFiles:    rpc.UndoFilesResult{TurnID: "turn-1", Files: []rpc.UndoFileEntry{{Path: "a.go", RestoredSHA: "abc123"}}},
		rpc.MethodHandoff:      rpc.HandoffResult{NewThreadID: "t-2", Brief: "continue"},
		rpc.MethodTopologyRead: rpc.TopologyReadResult{Recipe: "diamond", ActiveCount: 1, D2Source: "a -> b"},
		rpc.MethodThreadExport: rpc.ThreadExportResult{Content: "# Thread", Filename: "t-1.md"},
		rpc.MethodBugBundle:    rpc.BugBundleResult{BundlePath: "/tmp/bundle.json", RedactedCount: 3},
		rpc.MethodLSPQuery:     rpc.LSPQueryResult{Available: true, Hover: "func Parse()"},
	}}
	c := NewRPCClient(stub)
	ctx := t.Context()
	link := client.Link{Endpoint: "local", Generation: 1}
	runAllRPCCalls(t, c, ctx, link)
	want := []string{
		rpc.MethodPresetList, rpc.MethodPresetSet, rpc.MethodUsageRead, rpc.MethodFlowQuery,
		rpc.MethodSymbolSearch, rpc.MethodBtwAsk, rpc.MethodUndoFiles, rpc.MethodHandoff,
		rpc.MethodTopologyRead, rpc.MethodThreadExport, rpc.MethodBugBundle, rpc.MethodLSPQuery,
	}
	if !slices.Equal(stub.methods, want) {
		t.Fatalf("called methods = %v, want %v", stub.methods, want)
	}
}

func requireNoErr(t *testing.T, label string, err error, ok bool) {
	t.Helper()
	if err != nil || !ok {
		t.Fatalf("%s failed: err=%v ok=%v", label, err, ok)
	}
}

func runAllRPCCalls(t *testing.T, c *RPCClient, ctx context.Context, link client.Link) {
	t.Helper()
	pList, err := c.PresetList(ctx, link, rpc.PresetListParams{ThreadID: "t1"})
	requireNoErr(t, "PresetList", err, pList.Active == "balanced")
	requireNoErr(t, "PresetSet", c.PresetSet(ctx, link, rpc.PresetSetParams{ThreadID: "t1", Name: "balanced"}), true)
	usage, err := c.UsageRead(ctx, link, rpc.UsageReadParams{ThreadID: "t1", Refresh: true})
	requireNoErr(t, "UsageRead", err, usage.ReservePct == 18)
	flow, err := c.FlowQuery(ctx, link, rpc.FlowQueryParams{ThreadID: "t1"})
	requireNoErr(t, "FlowQuery", err, len(flow.Untouched) == 1)
	sym, err := c.SymbolSearch(ctx, link, rpc.SymbolSearchParams{Query: "Parse"})
	requireNoErr(t, "SymbolSearch", err, len(sym.Symbols) == 1)
	btw, err := c.BtwAsk(ctx, link, rpc.BtwAskParams{ThreadID: "t1", Question: "why?"})
	requireNoErr(t, "BtwAsk", err, btw.Answer == "42")
	runLedgerRPCCalls(t, c, ctx, link)
}

func runLedgerRPCCalls(t *testing.T, c *RPCClient, ctx context.Context, link client.Link) {
	t.Helper()
	undo, err := c.UndoFiles(ctx, link, rpc.UndoFilesParams{ThreadID: "t1", DryRun: true})
	requireNoErr(t, "UndoFiles", err, len(undo.Files) == 1)
	ho, err := c.Handoff(ctx, link, rpc.HandoffParams{ThreadID: "t1", Goal: "ship"})
	requireNoErr(t, "Handoff", err, ho.NewThreadID == "t-2")
	topo, err := c.TopologyRead(ctx, link, rpc.TopologyReadParams{ThreadID: "t1"})
	requireNoErr(t, "TopologyRead", err, topo.D2Source == "a -> b")
	exp, err := c.ThreadExport(ctx, link, rpc.ThreadExportParams{ThreadID: "t1", Format: "markdown"})
	requireNoErr(t, "ThreadExport", err, exp.Filename == "t-1.md")
	bug, err := c.BugBundle(ctx, link, rpc.BugBundleParams{ThreadID: "t1"})
	requireNoErr(t, "BugBundle", err, bug.RedactedCount == 3)
	lsp, err := c.LSPQuery(ctx, link, rpc.LSPQueryParams{Op: "hover", Path: "a.go", Line: 1})
	requireNoErr(t, "LSPQuery", err, lsp.Available)
}

func TestRPCClientErrorsAndCallConstructors(t *testing.T) {
	if _, err := NewRPCClient(nil).PresetList(t.Context(), client.Link{}, rpc.PresetListParams{}); !errors.Is(err, errNilCaller) {
		t.Fatalf("nil caller err = %v, want errNilCaller", err)
	}
	stub := &stubRPCCaller{failOn: rpc.MethodBtwAsk}
	if _, err := NewRPCClient(stub).BtwAsk(t.Context(), client.Link{}, rpc.BtwAskParams{}); err == nil {
		t.Fatal("expected error from failing caller")
	}
	calls := []Call{
		PresetListCall("1", "ep", rpc.PresetListParams{}),
		PresetSetCall("2", "ep", rpc.PresetSetParams{Name: "p"}),
		UsageReadCall("3", "ep", rpc.UsageReadParams{}),
		FlowQueryCall("4", "ep", rpc.FlowQueryParams{ThreadID: "t"}),
		SymbolSearchCall("5", "ep", rpc.SymbolSearchParams{Query: "q"}),
		BtwAskCall("6", "ep", rpc.BtwAskParams{ThreadID: "t", Question: "q"}),
		UndoFilesCall("7", "ep", rpc.UndoFilesParams{ThreadID: "t", DryRun: true}),
		HandoffCall("8", "ep", rpc.HandoffParams{ThreadID: "t"}),
		TopologyReadCall("9", "ep", rpc.TopologyReadParams{ThreadID: "t"}),
		ThreadExportCall("10", "ep", rpc.ThreadExportParams{ThreadID: "t"}),
		BugBundleCall("11", "ep", rpc.BugBundleParams{}),
		LSPQueryCall("12", "ep", rpc.LSPQueryParams{Op: "hover", Path: "a.go"}),
	}
	if len(calls) != 12 || calls[0].Method != rpc.MethodPresetList || calls[11].Method != rpc.MethodLSPQuery {
		t.Fatalf("unexpected call constructors: %+v", calls)
	}
}
