//go:build gui

package panel

import (
	"testing"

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
