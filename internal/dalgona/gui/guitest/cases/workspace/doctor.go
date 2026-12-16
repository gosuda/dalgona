//go:build gui

package workspace

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	local  = "Run local checks"
	online = "Run online checks"
)

func localDiagnostics(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodDiagnosticsRun] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.DiagnosticsRunParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Online {
			return nil, fmt.Errorf("local checks requested network access")
		}
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "ok", Check: "Configuration", Detail: "Valid"}}}, nil
	}
	return nil
}

func onlineDiagnostics(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodDiagnosticsRun] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.DiagnosticsRunParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if !req.Online {
			return nil, fmt.Errorf("online checks omitted the online flag")
		}
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{
			{Status: "ok", Check: "Configuration", Detail: "Valid"},
			{Status: "fail", Check: "Provider", Detail: "No response"},
		}, ExitCode: 1}, nil
	}
	return nil
}

func checks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	if !button(t, r, "Diagnose local · Connected", enabled).Selected || r.HasLabel("Stop checks") || r.HasLabel("Export diagnostics") {
		t.Fatal("diagnostics opened without the idle local selection")
	}
	button(t, r, online, enabled)
	return button(t, r, local, enabled)
}

func blockedChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("does not offer diagnostics"))
	button(t, r, online, disabled)
	return button(t, r, local, disabled)
}

func checking(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click(local))
	require(t, r.Wait("Running Local checks for local", "Stop checks"))
	button(t, r, local, disabled)
	button(t, r, online, disabled)
	return button(t, r, "Stop checks", enabled)
}

func stopChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	checking(t, r)
	require(t, r.Click("Stop checks"))
	require(t, r.Wait("Checks stopped; no result is shown as complete."))
	if r.HasLabel("Copy diagnostics") || r.HasLabel("Stop checks") {
		t.Fatal("cancelled run remained active or produced a report")
	}
	return button(t, r, local, enabled)
}

func failedChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click(local))
	require(t, r.Wait("Checks failed for local:"))
	if r.HasLabel("Export diagnostics") {
		t.Fatal("failed diagnostic run offered an export")
	}
	return button(t, r, local, enabled)
}

func retryChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	failedChecks(t, r)
	require(t, r.Click(local))
	require(t, r.Wait("Local checks for local", "OK · Configuration · Valid", "Exit code 0"))
	return button(t, r, "Export diagnostics", enabled)
}

func onlineChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click(online))
	require(t, r.Wait("Online checks for local", "OK · Configuration · Valid", "Failed · Provider · No response", "Exit code 1"))
	button(t, r, "Copy diagnostics", enabled)
	return button(t, r, "Export diagnostics", enabled)
}

func offlineChecks(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Fixture.Disconnect(guitest.EndpointID))
	require(t, r.Wait("Diagnose local · Offline"))
	require(t, r.Click(local))
	require(t, r.Wait("run on this computer while the daemon is not connected", "OK · Desktop · Bundled fonts loaded", "Exit code 0"))
	return button(t, r, "Export diagnostics", enabled)
}
