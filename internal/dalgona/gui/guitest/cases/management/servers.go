//go:build gui

package management

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func serverCases() []cases.Case {
	mcp := panel{47, "mcp", "MCP servers"}
	return []cases.Case{
		mcp.at("loading", "inventory", "Loading MCP configuration", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodMCPConfigRead] = pending
			return nil
		}, gatedServers),
		mcp.at("upgrade", "inventory", "upgrade that daemon to MCP configuration", without(rpc.FeatureMCPConfig), gatedServers),
		mcp.at("offline", "disconnect", "local is Offline; connect it to MCP configuration", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Connected with 0 tools."))
			offline(t, r)
			gatedServers(t, r)
		}),
		mcp.at("empty", "inventory", "No MCP servers are configured", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodMCPConfigRead] = func(context.Context, jsontext.Value) (any, error) {
				return rpc.MCPConfigInventory{Version: "v1"}, nil
			}
			f.Handlers[rpc.MethodMCPStatusList] = runtimePage(rpc.MCPStatusListResult{ConfigVersion: "v1"})
			return nil
		}, emptyServerInventory),
		mcp.at("failed", "retry", "MCP configuration did not load: A required service is unreachable", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodMCPConfigRead] = unavailable
			return nil
		}, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("MCP configuration did not load"))
			if !button(t, r, "Add user server").Disabled || button(t, r, "Reload").Disabled {
				t.Fatal("failed inventory must allow retry, not adding to an unknown configuration")
			}
		}),
		mcp.at("ready", "tools", "Connected with 2 tools.", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodMCPStatusList] = runtimePage(rpc.MCPStatusListResult{ConfigVersion: "v1", Data: []rpc.MCPServerRuntime{{
				Name: "workspace", Source: "user", RuntimeStatus: "connected", Tools: map[string]rpc.MCPTool{"search": {Name: "search"}, "read": {Name: "read"}},
			}}})
			return nil
		}, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Tools: read, search", "user configuration, editable", "stdio workspace-mcp"))
			if button(t, r, "Edit workspace").Disabled || button(t, r, "Remove workspace").Disabled {
				t.Fatal("editable user configuration lost its actions")
			}
		}),
		mcp.at("read-only", "inspect-project", "workspace configuration, read-only here", projectServer, inspectProjectServer),
		mcp.at("shadowed", "inspect", "Shadowed by an earlier entry with the same name", shadowedServer, checkEffectiveServer),
		mcp.at("starting", "runtime", "Starting.", runtimeState(rpc.MCPServerRuntime{Name: "workspace", Source: "user", RuntimeStatus: "starting"}), nil),
		mcp.at("failed", "discovery", "Failed: tool discovery timed out", runtimeState(rpc.MCPServerRuntime{Name: "workspace", Source: "user", RuntimeStatus: "failed", ToolsError: "tool discovery timed out"}), nil),
		mcp.at("incompatible", "missing-source", "mcpConfig:1 requires provenance", runtimeState(rpc.MCPServerRuntime{Name: "workspace", RuntimeStatus: "connected"}), unknownRuntime),
		mcp.at("stale", "changed-inventory", "configuration keeps changing", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodMCPStatusList] = runtimePage(rpc.MCPStatusListResult{ConfigVersion: "v2"})
			return nil
		}, unknownRuntime),
		mcp.at("dirty", "edit-command", "Edit user server workspace", nil, editServer),
		mcp.at("conflict", "retain-edits", "Your edits are kept below", conflictingWrite, retainServerEdits),
		mcp.at("authentication-required", "inspect", "Authentication required.", signInServer, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Authentication required.", "HTTP https://docs.example.invalid · OAuth"))
			if button(t, r, "Sign-in for docs").Disabled {
				t.Fatal("server requires authentication but offers no sign-in")
			}
		}),
		mcp.at("awaiting-input", "sign-in", "Waiting for your input.", signInServer, startSignIn),
		mcp.at("cancelled", "stop-sign-in", "Sign-in stopped; no credential changed.", signInServer, cancelSignIn),
	}
}

func emptyServerInventory(t *testing.T, r *guitest.Rig) {
	must(t, r.Until("empty inventory and completed runtime lookup", func() bool {
		return r.HasLabel("No MCP servers are configured") && !r.HasLabel("Loading runtime status")
	}))
	if button(t, r, "Add user server").Disabled || r.HasLabel("Runtime status did not load") {
		t.Fatal("empty inventory must be distinct from failed discovery")
	}
}

func inspectProjectServer(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("This workspace is not trusted.", "Not started."))
	if r.HasLabel("Edit project-docs") || r.HasLabel("Remove project-docs") || r.HasLabel("Connected with") {
		t.Fatal("untrusted project server acquired user actions or an unrelated runtime")
	}
}

func checkEffectiveServer(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Connected with 0 tools.", "discovered configuration, read-only here", "Shadowed by an earlier entry"))
	connected := 0
	for _, n := range r.Nodes {
		if n.Desc.Label == "Connected with 0 tools." {
			connected++
		}
	}
	if connected != 1 {
		t.Fatalf("runtime status appeared on %d entries; want only the effective user server", connected)
	}
}

func retainServerEdits(t *testing.T, r *guitest.Rig) {
	editServer(t, r)
	must(t, r.Click("Save server"))
	must(t, r.Wait("Your edits are kept below"))
	if r.Access.Find(t, "Command", platform.RoleTextField).Value != "workspace-index" || button(t, r, "Reload").Disabled {
		t.Fatal("conflict did not preserve the command and offer reload")
	}
}

func cancelSignIn(t *testing.T, r *guitest.Rig) {
	startSignIn(t, r)
	must(t, r.Click("Stop sign-in"))
	must(t, r.Wait("Retry Paste the redirect or code"))
	if r.HasLabel("Stop sign-in") || r.HasLabel("Redirect URL or authorization code") {
		t.Fatal("cancelled sign-in kept the active challenge")
	}
}

func gatedServers(t *testing.T, r *guitest.Rig) {
	disabledReload(t, r)
	if !button(t, r, "Add user server").Disabled {
		t.Fatal("cannot add a server without the inventory")
	}
}

func editServer(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Connected with 0 tools."))
	must(t, r.Click("Edit workspace"))
	edit(t, r, "Command", "workspace-index")
	if !r.Access.Find(t, "Server name", platform.RoleTextField).Disabled || !button(t, r, "Add user server").Disabled {
		t.Fatal("editing a server must lock its identity and prevent adding a second server")
	}
}

func runtimePage(page rpc.MCPStatusListResult) func(context.Context, jsontext.Value) (any, error) {
	return func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.MCPStatusListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID || p.ConfigVersion != "v1" || p.Cursor != "" {
			return nil, fmt.Errorf("unexpected MCP status request: %+v", p)
		}
		return page, nil
	}
}

func runtimeState(row rpc.MCPServerRuntime) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[rpc.MethodMCPStatusList] = runtimePage(rpc.MCPStatusListResult{ConfigVersion: "v1", Data: []rpc.MCPServerRuntime{row}})
		return nil
	}
}

func unknownRuntime(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Runtime status did not load", "Runtime state unknown."))
	if r.HasLabel("Connected with") || r.HasLabel("Not started.") || button(t, r, "Reload").Disabled {
		t.Fatal("invalid status page must not be treated as a known runtime state")
	}
}

func projectServer(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodMCPConfigRead] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.MCPConfigInventory{Version: "v1", Servers: []rpc.MCPServer{{
			Name: "project-docs", Source: "project", Effective: true, Config: rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: "project-index"},
		}}}, nil
	}
	return runtimeState(rpc.MCPServerRuntime{Name: "project-docs", Source: "user", RuntimeStatus: "connected"})(f)
}

func shadowedServer(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodMCPConfigRead] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.MCPConfigInventory{Version: "v1", TrustedWorkspace: true, Servers: []rpc.MCPServer{
			{Name: "workspace", Source: "user", Effective: true, Editable: true, Config: rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: "workspace-mcp"}},
			{Name: "workspace", Source: "discovered", Config: rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: "discovered-mcp"}},
		}}, nil
	}
	return nil
}

func conflictingWrite(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodMCPConfigWrite] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.MCPConfigWriteParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ExpectedVersion != "v1" || len(p.Edits) != 1 || p.Edits[0].Name != "workspace" || p.Edits[0].Action != "put" || p.Edits[0].Config == nil || p.Edits[0].Config.Command != "workspace-index" {
			return nil, fmt.Errorf("unexpected MCP edit for version %q", p.ExpectedVersion)
		}
		return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	return nil
}

func signInServer(f *guitest.Fixture) error {
	target := rpc.AuthTarget{Kind: rpc.AuthKindMCP, Name: "docs", ThreadID: guitest.ThreadID}
	f.Handlers[rpc.MethodMCPConfigRead] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.MCPConfigInventory{Version: "v1", TrustedWorkspace: true, Servers: []rpc.MCPServer{{
			Name: "docs", Source: "user", Editable: true, Effective: true, Config: rpc.MCPConfig{Kind: rpc.MCPKindHTTP, URL: "https://docs.example.invalid", OAuth: true},
		}}}, nil
	}
	f.Handlers[rpc.MethodAuthProviders] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{Target: target, DisplayName: "Docs", Flows: []string{rpc.AuthFlowManualCode}}}}, nil
	}
	f.Handlers[rpc.MethodAuthStart] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.AuthStartParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Target != target || p.Flow != rpc.AuthFlowManualCode || p.CallbackMode != rpc.AuthCallbackManual {
			return nil, fmt.Errorf("unexpected MCP sign-in target: %+v", p.Target)
		}
		return rpc.AuthStatus{TransactionID: "docs-flow", Target: target, State: rpc.AuthStateAwaitingInput}, nil
	}
	f.Handlers[rpc.MethodAuthCancel] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.AuthTransactionParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.TransactionID != "docs-flow" {
			return nil, fmt.Errorf("unexpected MCP transaction: %q", p.TransactionID)
		}
		return rpc.AuthCancelResponse{Status: rpc.AuthCancelCancelled}, nil
	}
	return runtimeState(rpc.MCPServerRuntime{Name: "docs", Source: "user", AuthStatus: "notLoggedIn"})(f)
}

func startSignIn(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Authentication required."))
	must(t, r.Click("Sign-in for docs"))
	must(t, r.Wait("Sign in with Paste the redirect or code"))
	must(t, r.Click("Sign in with Paste the redirect or code"))
	must(t, r.Wait("Stop sign-in", "Waiting for your input."))
	if button(t, r, "Stop sign-in").Disabled || !button(t, r, "Sign in with Paste the redirect or code").Disabled {
		t.Fatal("pending sign-in must offer cancellation, not a second transaction")
	}
}
