package state

import (
	"context"
	"errors"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

var errNilCaller = errors.New("RPC caller is nil")

type Caller interface {
	Call(ctx context.Context, link client.Link, method string, params, result any) error
}

type RPCClient struct {
	caller Caller
}

func NewRPCClient(caller Caller) *RPCClient {
	return &RPCClient{caller: caller}
}

func callRPC[P, R any](ctx context.Context, caller Caller, link client.Link, method string, params P) (R, error) {
	var zero R
	if caller == nil {
		return zero, errNilCaller
	}
	var out R
	if err := caller.Call(ctx, link, method, params, &out); err != nil {
		return zero, err
	}
	return out, nil
}

func (c *RPCClient) PresetList(ctx context.Context, link client.Link, p rpc.PresetListParams) (rpc.PresetListResult, error) {
	return callRPC[rpc.PresetListParams, rpc.PresetListResult](ctx, c.caller, link, rpc.MethodPresetList, p)
}

func (c *RPCClient) PresetSet(ctx context.Context, link client.Link, p rpc.PresetSetParams) error {
	_, err := callRPC[rpc.PresetSetParams, struct{}](ctx, c.caller, link, rpc.MethodPresetSet, p)
	return err
}

func (c *RPCClient) UsageRead(ctx context.Context, link client.Link, p rpc.UsageReadParams) (rpc.UsageReadResult, error) {
	return callRPC[rpc.UsageReadParams, rpc.UsageReadResult](ctx, c.caller, link, rpc.MethodUsageRead, p)
}

func (c *RPCClient) FlowQuery(ctx context.Context, link client.Link, p rpc.FlowQueryParams) (rpc.FlowQueryResult, error) {
	return callRPC[rpc.FlowQueryParams, rpc.FlowQueryResult](ctx, c.caller, link, rpc.MethodFlowQuery, p)
}

func (c *RPCClient) SymbolSearch(ctx context.Context, link client.Link, p rpc.SymbolSearchParams) (rpc.SymbolSearchResult, error) {
	return callRPC[rpc.SymbolSearchParams, rpc.SymbolSearchResult](ctx, c.caller, link, rpc.MethodSymbolSearch, p)
}

func (c *RPCClient) BtwAsk(ctx context.Context, link client.Link, p rpc.BtwAskParams) (rpc.BtwAskResult, error) {
	return callRPC[rpc.BtwAskParams, rpc.BtwAskResult](ctx, c.caller, link, rpc.MethodBtwAsk, p)
}

func (c *RPCClient) UndoFiles(ctx context.Context, link client.Link, p rpc.UndoFilesParams) (rpc.UndoFilesResult, error) {
	return callRPC[rpc.UndoFilesParams, rpc.UndoFilesResult](ctx, c.caller, link, rpc.MethodUndoFiles, p)
}

func (c *RPCClient) Handoff(ctx context.Context, link client.Link, p rpc.HandoffParams) (rpc.HandoffResult, error) {
	return callRPC[rpc.HandoffParams, rpc.HandoffResult](ctx, c.caller, link, rpc.MethodHandoff, p)
}

func (c *RPCClient) TopologyRead(ctx context.Context, link client.Link, p rpc.TopologyReadParams) (rpc.TopologyReadResult, error) {
	return callRPC[rpc.TopologyReadParams, rpc.TopologyReadResult](ctx, c.caller, link, rpc.MethodTopologyRead, p)
}

func (c *RPCClient) ThreadExport(ctx context.Context, link client.Link, p rpc.ThreadExportParams) (rpc.ThreadExportResult, error) {
	return callRPC[rpc.ThreadExportParams, rpc.ThreadExportResult](ctx, c.caller, link, rpc.MethodThreadExport, p)
}

func (c *RPCClient) BugBundle(ctx context.Context, link client.Link, p rpc.BugBundleParams) (rpc.BugBundleResult, error) {
	return callRPC[rpc.BugBundleParams, rpc.BugBundleResult](ctx, c.caller, link, rpc.MethodBugBundle, p)
}

func (c *RPCClient) LSPQuery(ctx context.Context, link client.Link, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	return callRPC[rpc.LSPQueryParams, rpc.LSPQueryResult](ctx, c.caller, link, rpc.MethodLSPQuery, p)
}

func PresetListCall(id CallID, endpoint client.EndpointID, p rpc.PresetListParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodPresetList, Params: p}
}

func PresetSetCall(id CallID, endpoint client.EndpointID, p rpc.PresetSetParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodPresetSet, Params: p}
}

func UsageReadCall(id CallID, endpoint client.EndpointID, p rpc.UsageReadParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodUsageRead, Params: p}
}

func FlowQueryCall(id CallID, endpoint client.EndpointID, p rpc.FlowQueryParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodFlowQuery, Params: p}
}

func SymbolSearchCall(id CallID, endpoint client.EndpointID, p rpc.SymbolSearchParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodSymbolSearch, Params: p}
}

func BtwAskCall(id CallID, endpoint client.EndpointID, p rpc.BtwAskParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodBtwAsk, Params: p}
}

func UndoFilesCall(id CallID, endpoint client.EndpointID, p rpc.UndoFilesParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodUndoFiles, Params: p}
}

func HandoffCall(id CallID, endpoint client.EndpointID, p rpc.HandoffParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodHandoff, Params: p}
}

func TopologyReadCall(id CallID, endpoint client.EndpointID, p rpc.TopologyReadParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodTopologyRead, Params: p}
}

func ThreadExportCall(id CallID, endpoint client.EndpointID, p rpc.ThreadExportParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodThreadExport, Params: p}
}

func BugBundleCall(id CallID, endpoint client.EndpointID, p rpc.BugBundleParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodBugBundle, Params: p}
}

func LSPQueryCall(id CallID, endpoint client.EndpointID, p rpc.LSPQueryParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodLSPQuery, Params: p}
}
