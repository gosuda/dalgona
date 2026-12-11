package state

import (
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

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
