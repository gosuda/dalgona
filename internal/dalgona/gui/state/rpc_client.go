package state

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

var errEmptyResult = errors.New("empty rpc result")

func PresetListCall(id CallID, endpoint client.EndpointID, p rpc.PresetListParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodPresetList, Params: p}
}

func PresetSetCall(id CallID, endpoint client.EndpointID, p rpc.PresetSetParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodPresetSet, Params: p}
}

func RoleSetCall(id CallID, endpoint client.EndpointID, p rpc.RoleSetParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodRoleSet, Params: p}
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

func RecipeRunCall(id CallID, endpoint client.EndpointID, p rpc.RecipeRunParams) Call {
	return Call{ID: id, Endpoint: endpoint, Method: rpc.MethodRecipeRun, Params: p, Operation: true}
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

func decodeRPCResult[T any](raw jsontext.Value) (T, error) {
	var out T
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, errEmptyResult
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

func DecodePresetListResult(raw jsontext.Value) (rpc.PresetListResult, error) {
	return decodeRPCResult[rpc.PresetListResult](raw)
}

func DecodePresetSetResult(raw jsontext.Value) (rpc.PresetListResult, error) {
	return decodeRPCResult[rpc.PresetListResult](raw)
}

func DecodeRoleSetResult(raw jsontext.Value) (rpc.RoleSetResult, error) {
	return decodeRPCResult[rpc.RoleSetResult](raw)
}

func DecodeRecipeRunResult(raw jsontext.Value) (rpc.RecipeRunResult, error) {
	return decodeRPCResult[rpc.RecipeRunResult](raw)
}

func DecodeTopologyUpdated(raw jsontext.Value) (rpc.TopologyUpdatedNotification, error) {
	return decodeRPCResult[rpc.TopologyUpdatedNotification](raw)
}
