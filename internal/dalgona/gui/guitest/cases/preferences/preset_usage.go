//go:build gui

package preferences

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const automatic = "Decider · Automatic · Smol · "

func presetUsageCases() []cases.Case {
	preset := guitest.Scene{Panel: "preset", Label: automatic + "Not checked"}
	usage := guitest.Scene{Panel: "usage", Label: "Spend summary"}
	return []cases.Case{
		{Component: 24, Route: "preset", State: "ready", Step: "thread-scope", Scene: preset, Exercise: func(t *testing.T, r *guitest.Rig) {
			presetReady(t, r)
			if !reveal(t, r, "deep Active", platform.RoleRadioButton).Checked {
				t.Fatal("thread preset is not the active selection")
			}
		}},
		{Component: 24, Route: "preset", State: "selected", Step: "choose-balanced", Scene: preset, Exercise: pickPreset},
		{Component: 24, Route: "preset", State: "applied", Step: "refresh-thread", Scene: guitest.Scene{Panel: "preset", Label: preset.Label, Setup: presetSave}, Exercise: applyPreset},
		{Component: 24, Route: "preset", State: "decider-choices", Step: "expand", Scene: preset, Exercise: deciderChoices},
		{Component: 24, Route: "preset", State: "decider-ready", Step: "check-automatic", Scene: guitest.Scene{Panel: "preset", Label: preset.Label, Setup: reply(rpc.MethodDeciderCheck, rpc.DeciderCheckResponse{OK: true, Model: "local/smol"}, nil)}, Exercise: checkDecider("Ready")},
		{Component: 24, Route: "preset", State: "decider-unavailable", Step: "check-automatic", Scene: guitest.Scene{Panel: "preset", Label: preset.Label, Setup: reply(rpc.MethodDeciderCheck, rpc.DeciderCheckResponse{Model: "local/smol", Error: &rpc.DeciderCheckError{Kind: "unavailable", Message: "Model unavailable"}}, nil)}, Exercise: checkDecider("Unavailable")},
		{Component: 24, Route: "preset", State: "decider-failed", Step: "offer-retry", Scene: guitest.Scene{Panel: "preset", Label: "Decider · Unavailable", Setup: reply(rpc.MethodDeciderList, nil, errors.New("decider list unavailable"))}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Preset")
			reveal(t, r, "Retry decider", platform.RoleButton)
		}},
		{Component: 24, Route: "usage", State: "ready", Step: "open", Scene: usage, Exercise: usageSummary},
		{Component: 24, Route: "usage", State: "quotas", Step: "scroll-providers", Scene: usage, Exercise: usageQuotas},
		{Component: 24, Route: "usage", State: "empty", Step: "open", Scene: guitest.Scene{Panel: "usage", Label: "Spend summary", Setup: reply(rpc.MethodUsageRead, rpc.UsageReadResult{}, nil)}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Usage")
			require(t, r.Wait("Thread $0.00 · Total $0.00"))
			button(t, r, "Refresh")
		}},
		{Component: 24, Route: "usage", State: "loading", Step: "open", Scene: guitest.Scene{Panel: "usage", Label: "Loading spend", Setup: func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodUsageRead] = pending
			return nil
		}}, Exercise: refreshing},
		{Component: 24, Route: "usage", State: "failed", Step: "offer-refresh", Scene: guitest.Scene{Panel: "usage", Label: "Could not read usage", Setup: reply(rpc.MethodUsageRead, nil, errors.New("quota service unavailable"))}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Usage")
			button(t, r, "Refresh")
			if r.HasLabel("Spend summary") {
				t.Fatal("failed read presented spend as loaded")
			}
		}},
		{Component: 24, Route: "usage", State: "retrying", Step: "refresh", Scene: guitest.Scene{Panel: "usage", Label: "Could not read usage", Setup: retryUsage}, Exercise: func(t *testing.T, r *guitest.Rig) {
			require(t, r.Click("Refresh"))
			require(t, r.Wait("Refreshing", "Loading spend"))
			refreshing(t, r)
		}},
	}
}

func presetReady(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dialog(t, r, "Preset")
	require(t, r.Wait("Scope"))
	button(t, r, automatic+"Not checked")
	if !r.Access.Find(t, "Apply preset", platform.RoleButton).Disabled {
		t.Fatal("unchanged preset can be applied again")
	}
}

func pickPreset(t *testing.T, r *guitest.Rig) {
	t.Helper()
	presetReady(t, r)
	choose(t, r, "balanced Built-in")
	button(t, r, "Apply preset")
}

func presetSave(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodPresetSet] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.PresetSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p != (rpc.PresetSetParams{ThreadID: guitest.ThreadID, Name: "balanced", Scope: rpc.PresetScopeThread}) {
			return nil, errors.New("expected the balanced preset on the open thread")
		}
		return rpc.PresetListResult{Active: p.Name, Scope: p.Scope, ThreadPreset: p.Name, Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "claude-sonnet-4", Effort: "medium", Scope: p.Scope},
		}}, nil
	}
	return nil
}

func applyPreset(t *testing.T, r *guitest.Rig) {
	pickPreset(t, r)
	require(t, r.Click("Apply preset"))
	require(t, r.Until("balanced preset applied to the open thread", func() bool {
		v, ok := r.View.Thread(state.ThreadKey{Thread: guitest.ThreadID, Endpoint: guitest.EndpointID})
		return ok && v.Model == "claude-sonnet-4" && v.Effort == "medium" && !has(r, "Preset", platform.RoleDialog)
	}))
}

func deciderChoices(t *testing.T, r *guitest.Rig) {
	presetReady(t, r)
	r.Access.Request(t, reveal(t, r, "Change decider", platform.RoleButton), platform.ActionActivate)
	require(t, r.Wait("Hide choices"))
	if !reveal(t, r, "Automatic", platform.RoleRadioButton).Checked || reveal(t, r, "Smol", platform.RoleRadioButton).Checked {
		t.Fatal("automatic resolution was confused with a saved Smol choice")
	}
}

func checkDecider(status string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		presetReady(t, r)
		r.Access.Request(t, button(t, r, automatic+"Not checked"), platform.ActionActivate)
		require(t, r.Wait(automatic+status))
		row := button(t, r, automatic+status)
		if status == "Unavailable" && row.Description != "Model unavailable" {
			t.Fatalf("decider failure not associated with the row: %q", row.Description)
		}
	}
}

func usageSummary(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dialog(t, r, "Usage")
	button(t, r, "Refresh")
	require(t, r.Wait("Thread $0.42 · Total $2.18 · Context reserve 24%", "Thread: Polish desktop chrome surfaces on Local"))
}

func usageQuotas(t *testing.T, r *guitest.Rig) {
	usageSummary(t, r)
	before := button(t, r, "Refresh").Bounds
	scrollToText(t, r, "google · unavailable")
	if before != button(t, r, "Refresh").Bounds || !r.HasLabel("Thread: Polish desktop chrome surfaces on Local") {
		t.Fatal("the quota list displaced the thread context or refresh button")
	}
}

func refreshing(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Usage")
	refresh := r.Access.Find(t, "Refreshing", platform.RoleButton)
	if !refresh.Disabled || refresh.Bounds.Empty() || r.HasLabel("Could not read usage") {
		t.Fatal("pending read must replace the error and disable Refresh")
	}
}

func retryUsage(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodUsageRead] = func(ctx context.Context, raw jsontext.Value) (any, error) {
		var p rpc.UsageReadParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID || !p.Refresh {
			return nil, errors.New("quota service unavailable")
		}
		return pending(ctx, raw)
	}
	return nil
}
