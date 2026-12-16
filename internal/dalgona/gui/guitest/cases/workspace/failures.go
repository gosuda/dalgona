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

const record = "2026-09-20T11:00:00Z · tool_error · shell · content removed"

func noRecords(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodFailuresList] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.FailuresListResult{}, nil
	}
	return nil
}

func masked(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodFailuresRead] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.FailureReadParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ID != "failure-1" {
			return nil, fmt.Errorf("wrong failure record %q", req.ID)
		}
		return rpc.FailureRecord{ID: req.ID, Time: "2026-09-20T11:00:00Z", Class: "tool_error", Tool: "shell", ContentFree: true}, nil
	}
	return nil
}

func removed(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodFailuresRead] = func(context.Context, jsontext.Value) (any, error) {
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	}
	return nil
}

func restricted(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodReportingRead] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.ReportingState{
			Method: "gh", Authorization: "unavailable", UncertainCount: 2,
			Restriction: &rpc.ReportingRestriction{Kind: "policy", Message: "Reporting disabled for this workspace"},
		}, nil
	}
	return nil
}

func records(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait(record, "Enable reporting", "Send masked failure excerpts."))
	if !button(t, r, "Failures on local · Connected", enabled).Selected || !button(t, r, "Report with gh", enabled).Selected {
		t.Fatal("wrong endpoint or reporter selected")
	}
	button(t, r, "Enable reporting", disabled)
	return button(t, r, record, enabled)
}

func loadingRecords(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("Loading failure records", "Enable reporting"))
	return button(t, r, "Reload", disabled)
}

func emptyRecords(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("No failure records on local.", "Enable reporting"))
	button(t, r, "Enable reporting", disabled)
	return button(t, r, "Reload", enabled)
}

func failedRecords(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("Failure records did not load:", "Enable reporting"))
	if r.HasLabel("No failure records") {
		t.Fatal("unavailable records reported as an empty history")
	}
	return button(t, r, "Reload", enabled)
}

func reloadRecords(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	failedRecords(t, r)
	require(t, r.Click("Reload"))
	return emptyRecords(t, r)
}

func blockedRecords(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("does not offer failure records", "does not offer failure reporting"))
	if r.HasLabel("Enable reporting") || r.HasLabel("Report with gh") {
		t.Fatal("missing reporting feature offered configuration")
	}
	return button(t, r, "Failures on local · Connected", enabled)
}

func readRecord(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	records(t, r)
	require(t, r.Click(record))
	require(t, r.Wait("Record failure-1 on local", "Error: unavailable", "Output: unavailable", "Arguments: unavailable"))
	button(t, r, "Enable reporting", disabled)
	return button(t, r, "Export record", enabled)
}

func gone(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	n := records(t, r)
	require(t, r.Click(record))
	require(t, r.Wait("The record is gone"))
	if r.HasLabel("Export record") {
		t.Fatal("removed record offered for export")
	}
	return n
}

func reporting(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait(record, "Reporting is restricted (policy)", "2 reports have an uncertain delivery", "Reporting is unavailable"))
	if r.HasLabel("Enable reporting") || r.HasLabel("Type yes") {
		t.Fatal("unavailable reporter accepted consent")
	}
	return button(t, r, "Report with gh", enabled)
}

func excerpt(f *guitest.Fixture) error {
	summary := rpc.FailureSummary{ID: "failure-2", Time: "2026-09-20T12:00:00Z", Class: "tool_error", Tool: "read"}
	f.Handlers[rpc.MethodFailuresList] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.FailuresListResult{Records: []rpc.FailureSummary{summary}}, nil
	}
	f.Handlers[rpc.MethodFailuresRead] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.FailureReadParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ID != summary.ID {
			return nil, rpc.NativeKind(rpc.ErrorNotFound)
		}
		return rpc.FailureRecord{ID: req.ID, Time: summary.Time, Class: summary.Class, Tool: summary.Tool, Error: "Access to [masked] was denied", Args: "[masked]"}, nil
	}
	return nil
}

func readExcerpt(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	const row = "2026-09-20T12:00:00Z · tool_error · read · local only"
	require(t, r.Wait(row, "Enable reporting"))
	require(t, r.Click(row))
	require(t, r.Wait("Record failure-2 on local", "Error: Access to [masked] was denied", "Arguments: [masked]"))
	button(t, r, "Enable reporting", disabled)
	return button(t, r, "Export record", enabled)
}
