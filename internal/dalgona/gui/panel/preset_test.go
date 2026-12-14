//go:build gui

package panel

import (
	"slices"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func samplePresetResult() rpc.PresetListResult {
	return rpc.PresetListResult{
		Active:          "Balanced",
		Scope:           rpc.PresetScopeThread,
		GlobalActive:    "Balanced",
		ThreadPreset:    "Deep",
		PresetInherited: false,
		Advisor:         "anthropic/claude-fable-5-1",
		Presets: []rpc.PresetItem{
			{
				Name:    "Balanced",
				Default: "anthropic/claude-sonnet-4",
				Slow:    "anthropic/claude-opus-4",
				Smol:    "anthropic/claude-haiku-4",
				Advisor: "anthropic/claude-fable-5-1",
				Builtin: true,
			},
			{
				Name:    "Deep",
				Default: "anthropic/claude-opus-4",
				Slow:    "openai/o3",
				Smol:    "anthropic/claude-haiku-4",
				Advisor: "anthropic/claude-fable-5-1",
				Active:  true,
				Builtin: true,
			},
		},
		Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "anthropic/claude-opus-4", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSlow:    {Role: rpc.PresetRoleSlow, Model: "openai/o3", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSmol:    {Role: rpc.PresetRoleSmol, Model: "anthropic/claude-haiku-4", Effort: "low", Inherited: false, Scope: rpc.PresetScopeThread},
			rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "anthropic/claude-fable-5-1", Effort: "medium", Inherited: true, Scope: rpc.PresetScopeGlobal},
		},
	}
}

func TestPresetPanelScopeToggleAndResetThreadOverride(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "preset", Thread: threadA})

	listCall := h.call(rpc.MethodPresetList)
	h.answer(listCall, samplePresetResult())

	h.want("This thread", "Global default", "Active preset: Deep", "Reset preset", "advisor anthropic/claude-fable-5-1")

	h.take()
	h.click("Global default")
	h.want("Active preset: Balanced")
	h.reject("Reset preset")

	h.choose("Deep Built-in")
	h.click("Apply preset")
	setCall := h.call(rpc.MethodPresetSet)
	got := params[rpc.PresetSetParams](t, setCall)
	if got.Scope != rpc.PresetScopeGlobal || got.Name != "Deep" || got.Reset {
		t.Fatalf("Global PresetSetParams = %+v", got)
	}
	h.answer(setCall, struct{}{})

	h.open(shell.Route{Panel: "preset", Thread: threadA})
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())
	h.take()
	h.click("Reset preset")
	resetCall := h.call(rpc.MethodPresetSet)
	resetGot := params[rpc.PresetSetParams](t, resetCall)
	if resetGot.Scope != rpc.PresetScopeThread || !resetGot.Reset || resetGot.Name != "" || resetGot.ThreadID != threadA.Thread {
		t.Fatalf("Reset PresetSetParams = %+v", resetGot)
	}
	h.answer(resetCall, struct{}{})
	_ = h.call(rpc.MethodPresetList)
}

func assertRoleResetDisabled(t *testing.T, h *harness, label string, wantDisabled bool) {
	t.Helper()
	btn, ok := h.button(label)
	if !ok || btn.Desc.Disabled != wantDisabled {
		t.Fatalf("%s disabled=%v (ok=%v), want %v", label, btn.Desc.Disabled, ok, wantDisabled)
	}
}

func TestPresetPanelFourRolesInheritedAndRoleSetReset(t *testing.T) {
	h := newHarness(t)
	h.snap.Endpoints[0].Models = []rpc.Model{{ID: "openai/gpt-6.1-sol", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "max"}}}}
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "preset", Thread: threadA})
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())

	h.want(
		"default · anthropic/claude-opus-4 · high · Inherited",
		"slow · openai/o3 · high · Inherited",
		"smol · anthropic/claude-haiku-4 · low · Overridden",
		"advisor · anthropic/claude-fable-5-1 · medium · Inherited",
	)
	assertRoleResetDisabled(t, h, "Reset default", true)
	assertRoleResetDisabled(t, h, "Reset smol", false)
	assertRoleResetRoundTrip(t, h)
	assertRoleSaveRoundTrip(t, h)
}

func TestPresetRoleEffortFollowsTheModelAndSavesAutoInBothScopes(t *testing.T) {
	for _, scope := range []string{rpc.PresetScopeThread, rpc.PresetScopeGlobal} {
		h := newHarness(t)
		h.thread = threadA
		result := samplePresetResult()
		model := result.Roles[rpc.PresetRoleSlow].Model
		h.snap.Endpoints[0].Models = []rpc.Model{
			{ID: model, SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "auto"}, {ReasoningEffort: "high"}}},
			{ID: result.Roles[rpc.PresetRoleAdvisor].Model, SupportedReasoningEfforts: threeEfforts()},
		}
		h.open(shell.Route{Panel: "preset", Thread: threadA})
		h.answer(h.call(rpc.MethodPresetList), result)
		if scope == rpc.PresetScopeGlobal {
			h.click("Global default")
		}
		h.click("Edit advisor")
		h.reject("auto")
		h.click("Edit slow")
		for _, label := range []string{"max", "medium"} {
			if _, found := h.button(label); found {
				t.Fatalf("slow role offered undeclared effort %q", label)
			}
		}
		h.click("auto")
		h.click("Save role")
		got := params[rpc.RoleSetParams](t, h.call(rpc.MethodRoleSet))
		if got.Scope != scope || got.Role != rpc.PresetRoleSlow || got.Model != model || got.Effort != "auto" {
			t.Fatalf("wrong role effort or scope: %+v", got)
		}
	}
}

func assertRoleResetRoundTrip(t *testing.T, h *harness) {
	t.Helper()
	h.take()
	h.click("Reset smol")
	resetParams := params[rpc.RoleSetParams](t, h.call(rpc.MethodRoleSet))
	if resetParams.Role != rpc.PresetRoleSmol || !resetParams.Reset || resetParams.Scope != rpc.PresetScopeThread {
		t.Fatalf("Reset RoleSetParams = %+v", resetParams)
	}
	if resetParams.Model != "" || resetParams.Effort != "" {
		t.Fatalf("Reset RoleSetParams kept model/effort: %+v", resetParams)
	}
	h.answer(h.call(rpc.MethodRoleSet), resetSmolResult())
	h.want("smol · anthropic/claude-haiku-4 · low · Inherited")
}

func assertRoleSaveRoundTrip(t *testing.T, h *harness) {
	t.Helper()
	h.take()
	h.click("Edit advisor")
	h.panels.preset.roleModel.clear()
	h.typeInto(&h.panels.preset.roleModel, "openai/gpt-6.1-sol")
	h.click("max")
	h.click("Save role")
	saveParams := params[rpc.RoleSetParams](t, h.call(rpc.MethodRoleSet))
	if saveParams.Role != rpc.PresetRoleAdvisor || saveParams.Model != "openai/gpt-6.1-sol" || saveParams.Effort != "max" {
		t.Fatalf("Save RoleSetParams = %+v", saveParams)
	}
	if saveParams.Reset || saveParams.Scope != rpc.PresetScopeThread {
		t.Fatalf("Save RoleSetParams flags = %+v", saveParams)
	}
}

func resetSmolResult() rpc.RoleSetResult {
	return rpc.RoleSetResult{
		Scope:     rpc.PresetScopeThread,
		Role:      rpc.PresetRoleSmol,
		Model:     "anthropic/claude-haiku-4",
		Effort:    "low",
		Inherited: true,
		Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "anthropic/claude-opus-4", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSlow:    {Role: rpc.PresetRoleSlow, Model: "openai/o3", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSmol:    {Role: rpc.PresetRoleSmol, Model: "anthropic/claude-haiku-4", Effort: "low", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "anthropic/claude-fable-5-1", Effort: "medium", Inherited: true, Scope: rpc.PresetScopeGlobal},
		},
	}
}

const deciderRoute = "decisions:openrouter/typesafe/jev-1.14"

func deciderOptions(selected string) rpc.DeciderListResponse {
	resolved := selected
	if resolved == "" {
		resolved = "llm:smol"
	}
	return rpc.DeciderListResponse{
		Selected: selected, Resolved: resolved,
		Candidates: []rpc.DeciderCandidate{
			{Spec: deciderRoute, Label: "OpenRouter Jev", Provider: "openrouter", Authenticated: true},
			{Spec: "decisions:openai/gpt-6-luna", Label: "Luna", Provider: "openai"},
			{Spec: "llm:smol", Label: "Smol", Provider: "local", Authenticated: true},
		},
	}
}

func openDecider(t *testing.T, selected string) *harness {
	t.Helper()
	h := newHarness(t)
	h.thread = threadA
	h.open(shell.Route{Panel: "preset", Thread: threadB})
	list := h.call(rpc.MethodDeciderList)
	if list.Endpoint != box || len(rawParams(t, list)) != 0 {
		t.Fatalf("decider list must use the panel endpoint with no thread override: %+v", list)
	}
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())
	h.answer(list, deciderOptions(selected))
	h.take()
	return h
}

func TestDeciderKeyboardRecheckDoesNotPinAutomaticToTheResolvedModel(t *testing.T) {
	h := openDecider(t, "")
	h.want("Automatic · Smol · Not checked")
	h.focus(&h.panels.frame.dismiss.Clickable)
	h.press(key.NameTab, 0)
	h.press(key.NameReturn, 0)
	check := h.call(rpc.MethodDeciderCheck)
	if check.Endpoint != box || rawParams(t, check)["spec"] != "" || slices.Contains(h.methods(), rpc.MethodDeciderSet) {
		t.Fatalf("rechecking automatic changed the saved model or endpoint: %v", h.intents)
	}
	h.want("Automatic · Smol · Checking")
	h.answer(check, rpc.DeciderCheckResponse{OK: true, Model: "local/tiny"})
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions(""))
	h.want("Automatic · Smol · Ready")
	h.focus(&h.panels.preset.decider.row.Clickable)
	h.take()
	h.press(key.NameTab, 0)
	h.press(key.NameReturn, 0)
	h.press(key.NameTab, 0)
	h.press(key.NameTab, 0)
	h.press(key.NameReturn, 0)
	save := h.call(rpc.MethodDeciderSet)
	if save.Endpoint != box || params[rpc.DeciderSetParams](t, save).Spec != deciderRoute || slices.Contains(h.methods(), rpc.MethodDeciderCheck) {
		t.Fatalf("keyboard selection lost the nested model name or checked before saving: %v", h.intents)
	}
	h.want("Decider · Saving")
	h.answer(save, deciderOptions(deciderRoute))
	h.want("OpenRouter Jev · Checking")
	check = h.call(rpc.MethodDeciderCheck)
	if check.Endpoint != box || params[rpc.DeciderCheckParams](t, check).Spec != deciderRoute {
		t.Fatalf("checked a different model or endpoint: %+v", check)
	}
}

func TestDeciderUnauthenticatedChoiceOpensProviderLoginWithoutSaving(t *testing.T) {
	h := openDecider(t, "")
	h.click("Change decider")
	h.choose("Luna · Sign in with /login openai")
	if len(h.opened) != 1 || h.opened[0] != (shell.Route{Panel: "login", Thread: threadB, Context: "openai"}) {
		t.Fatalf("login lost the vendor or endpoint: %+v", h.opened)
	}
	if calls := h.methods(); len(calls) != 0 {
		t.Fatalf("unauthenticated choice submitted %v", calls)
	}
}

func TestDeciderSetFailureKeepsThePreviousSelectionAndAllowsRetry(t *testing.T) {
	h := openDecider(t, deciderRoute)
	h.click("Change decider")
	h.choose("Automatic")
	save := h.call(rpc.MethodDeciderSet)
	if rawParams(t, save)["spec"] != "" {
		t.Fatalf("automatic must clear the saved spec: %+v", save)
	}
	h.fail(save, "settings file is read-only")
	h.want("settings file is read-only", "OpenRouter Jev · Not checked")
	if n, ok := h.node(semantic.RadioButton, "OpenRouter Jev"); !ok || !n.Desc.Selected || slices.Contains(h.methods(), rpc.MethodDeciderCheck) {
		t.Fatalf("failed save lost the previous selection or checked the new one: %v", h.intents)
	}
	h.take()
	h.choose("Automatic")
	h.answer(h.call(rpc.MethodDeciderSet), deciderOptions(""))
	if c := h.call(rpc.MethodDeciderCheck); rawParams(t, c)["spec"] != "" {
		t.Fatalf("restoring automatic checked a pinned model: %+v", c)
	}
	h.want("Automatic · Smol")
	h.reject("settings file is read-only")
}

func TestDeciderLateFailureCannotReplaceANewerCheck(t *testing.T) {
	h := openDecider(t, "")
	h.click("Change decider")
	h.choose("Smol")
	h.answer(h.call(rpc.MethodDeciderSet), deciderOptions("llm:smol"))
	old := h.call(rpc.MethodDeciderCheck)
	h.take()
	h.choose("OpenRouter Jev")
	h.answer(h.call(rpc.MethodDeciderSet), deciderOptions(deciderRoute))
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{OK: true, Model: "typesafe/jev-1.14"})
	h.answer(old, rpc.DeciderCheckResponse{Model: "smol", Error: &rpc.DeciderCheckError{Kind: "network", Message: "old network error"}})
	h.want("OpenRouter Jev · Ready")
	h.reject("old network error", "Unavailable")
	h.open(shell.Route{Panel: "preset", Thread: threadB})
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions(deciderRoute))
	h.want("OpenRouter Jev · Not checked")
	h.reject("OpenRouter Jev · Ready")
}

func TestDeciderFailedCheckCanRetryWithoutRewritingAndRoutesExpiredLogin(t *testing.T) {
	h := openDecider(t, deciderRoute)
	h.click("Decider · OpenRouter Jev · Not checked")
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{Model: "openrouter/typesafe/jev-1.14", Error: &rpc.DeciderCheckError{Kind: "rate", Message: "rate limit reached"}})
	if n, ok := h.button("Decider · OpenRouter Jev · Unavailable"); !ok || n.Desc.Description != "rate limit reached" {
		t.Fatalf("unavailable decider lost its accessible failure reason: %+v", n.Desc)
	}
	h.take()
	h.click("Decider · OpenRouter Jev · Unavailable")
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{Model: "openrouter/typesafe/jev-1.14", Error: &rpc.DeciderCheckError{Kind: "signin", Message: "credential expired"}})
	h.click("Decider · OpenRouter Jev · Sign in with /login openrouter")
	if len(h.opened) != 1 || h.opened[0].Context != "openrouter" || slices.Contains(h.methods(), rpc.MethodDeciderSet) {
		t.Fatalf("expired login sent %v and opened %+v", h.intents, h.opened)
	}
}

func TestDeciderListFailureCanRetryWithoutReloadingPresets(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "preset"})
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())
	h.want("Decider · Loading")
	h.fail(h.call(rpc.MethodDeciderList), "decider service offline")
	h.want("Decider · Unavailable", "Could not load decider: decider service offline", "Active preset: Balanced")
	h.take()
	h.click("Retry decider")
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions(""))
	h.want("Automatic · Smol")
	h.reject("Decider · Unavailable", "decider service offline")
	if slices.Contains(h.methods(), rpc.MethodPresetList) {
		t.Fatal("retrying the decider reloaded unrelated presets")
	}
}

func TestPresetRoleReplacementOmitsUndeclaredNone(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Endpoints[0].Models = []rpc.Model{{ID: "vendor/plain", DefaultReasoningEffort: "none", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{}}}
	h.open(shell.Route{Panel: "preset", Thread: threadA})
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())
	h.click("Edit slow")
	f := &h.panels.preset.roleModel
	f.clear()
	h.typeInto(f, "vendor/plain")
	h.click("Save role")
	if got := params[rpc.RoleSetParams](t, h.call(rpc.MethodRoleSet)); got.Model != "vendor/plain" || got.Effort != "" {
		t.Fatalf("model without effort levels saved %+v", got)
	}
}

func TestPresetRoleReplacementSavesDeclaredDefault(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Endpoints[0].Models = []rpc.Model{{ID: "vendor/new", DefaultReasoningEffort: "low", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "auto"}, {ReasoningEffort: "low"}}}}
	h.open(shell.Route{Panel: "preset", Thread: threadA})
	h.answer(h.call(rpc.MethodPresetList), samplePresetResult())
	h.click("Edit slow")
	f := &h.panels.preset.roleModel
	f.clear()
	h.typeInto(f, "vendor/new")
	if got := h.panels.preset.roleEffort; got != "low" {
		t.Errorf("editor effort = %q, want low", got)
	}
	h.click("Save role")
	if got := params[rpc.RoleSetParams](t, h.call(rpc.MethodRoleSet)); got.Effort != "low" {
		t.Fatalf("replacement effort = %q, want low", got.Effort)
	}
}
