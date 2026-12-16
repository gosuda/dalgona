//go:build gui

package preferences

import (
	"image"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func modelCases() []cases.Case {
	catalog := rpc.ModelListResponse{Data: []rpc.Model{
		{ID: "archived", DisplayName: "Archived model", Hidden: true},
		{ID: "claude-sonnet-4", DisplayName: "Claude Sonnet 4", Description: "Balanced coding", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "high"}}},
		{ID: "openai/reviewer", DisplayName: "Reviewer", Description: "Code review", DefaultReasoningEffort: "auto", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "auto"}, {ReasoningEffort: "medium"}}},
	}}
	models := guitest.Scene{Panel: "model", Label: "Models", Setup: reply("model/list", catalog, nil)}
	return []cases.Case{
		{Component: 24, Route: "model", State: "ready", Step: "hide-archived", Scene: models, Exercise: visibleModels},
		{Component: 24, Route: "model", State: "selected", Step: "default-effort", Scene: models, Exercise: selectModel},
		{Component: 24, Route: "model", State: "save-failed", Step: "retain-selection", Scene: guitest.Scene{Panel: "model", Label: "Models", Setup: reply("config/batchWrite", nil, &rpc.RPCError{Code: rpc.CodeInternal, Message: "model configuration is read-only"})}, Exercise: modelFailure},
		{Component: 24, Route: "model", State: "unavailable", Step: "offer-login", Scene: guitest.Scene{Panel: "model", Label: "No models.", Setup: reply("model/list", rpc.ModelListResponse{}, nil)}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Choose a model")
			button(t, r, "Log in")
			if has(r, "Use model", platform.RoleButton) {
				t.Fatal("empty catalog offered a model save")
			}
		}},
		{Component: 24, Route: "model", State: "failed", Step: "offer-retry", Scene: guitest.Scene{Panel: "model", Label: "Unable to list models", Setup: reply("model/list", nil, &rpc.RPCError{Code: rpc.CodeInternal, Message: "catalog unavailable"})}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Choose a model")
			reveal(t, r, "Try again", platform.RoleButton)
		}},
		{Component: 24, Route: "model", State: "filtered", Step: "mention-query", Scene: guitest.Scene{Setup: models.Setup, Draft: "@m:reviewer"}, Exercise: modelQuery("@m:reviewer")},
		{Component: 24, Route: "model", State: "filtered-empty", Step: "mention-query", Scene: guitest.Scene{Setup: models.Setup, Draft: "@m:archived"}, Exercise: modelQuery("@m:archived")},
	}
}

func visibleModels(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dialog(t, r, "Choose a model")
	button(t, r, "Use model")
	first := r.Access.Find(t, "Claude Sonnet 4", platform.RoleRadioButton)
	if !first.Checked || first.Description != "Balanced coding" || first.Bounds.Empty() || has(r, "Archived model", platform.RoleRadioButton) {
		t.Fatalf("hidden model not suppressed or wrong current model: %+v", first)
	}
}

func selectModel(t *testing.T, r *guitest.Rig) {
	visibleModels(t, r)
	choose(t, r, "Reviewer")
	if !reveal(t, r, "auto", platform.RoleRadioButton).Checked || has(r, "high", platform.RoleRadioButton) {
		t.Fatal("selecting Reviewer did not replace the unsupported high effort with auto")
	}
}

func modelFailure(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Choose a model")
	choose(t, r, "GPT-5.4")
	require(t, r.Click("Use model"))
	require(t, r.Until("model save returned", func() bool { return has(r, "Use model", platform.RoleButton) }))
	if !r.Access.Find(t, "GPT-5.4", platform.RoleRadioButton).Checked || r.View.Endpoints()[0].Config.Model != "claude-sonnet-4" {
		t.Fatal("failed model write lost the pending choice or changed the endpoint")
	}
	scrollToText(t, r, "Could not save: model configuration is read-only")
}

func modelQuery(query string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		k := state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
		require(t, r.Until("model query and catalog loaded", func() bool {
			return len(r.View.Endpoints()[0].Models) == 3 && r.View.Draft(k).Text == query
		}))
		if r.Size == image.Pt(320, 320) && r.Metric.PxPerSp == 2 {
			clippedComposer(t, r)
			return
		}
		if query == "@m:reviewer" {
			reviewerSuggestion(t, r)
			return
		}
		require(t, r.Wait("No matching models"))
		if has(r, "archived", platform.RoleButton) {
			t.Fatal("hidden model leaked into mention results")
		}
	}
}

func reviewerSuggestion(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("Models", "openai/reviewer"))
	match := visibleSuggestion(t, r, "openai/reviewer")
	if !match.Selected || match.Disabled || !match.Selectable || match.Description != "Reviewer" {
		t.Fatal("the mention picker did not narrow the selection to Reviewer")
	}
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Selectable && n.Name == "claude-sonnet-4" {
			t.Fatal("unrelated model remained selectable in the mention picker")
		}
	}
}

func visibleSuggestion(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	match := r.Access.Find(t, name, platform.RoleButton)
	row, ok := r.Button(name)
	if !ok || row.Desc.Bounds.Empty() || !row.Desc.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("model suggestion outside the composer: %v", row.Desc.Bounds)
	}
	return match
}
