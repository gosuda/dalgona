package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"reflect"
	"strings"
	"testing"
)

func TestPresetMethodConstants(t *testing.T) {
	if MethodPresetList != "dalgona/preset/list" {
		t.Fatalf("MethodPresetList = %q", MethodPresetList)
	}
	if MethodPresetSet != "dalgona/preset/set" {
		t.Fatalf("MethodPresetSet = %q", MethodPresetSet)
	}
	if MethodRoleSet != "dalgona/role/set" {
		t.Fatalf("MethodRoleSet = %q", MethodRoleSet)
	}
	if MethodUsageRead != "dalgona/usage/read" {
		t.Fatalf("MethodUsageRead = %q", MethodUsageRead)
	}
}

func TestPresetWireRoundtrip(t *testing.T) {
	want := PresetListResult{
		Active: "Balanced",
		Presets: []PresetItem{
			{
				Name:    "Balanced",
				Default: "anthropic/claude-opus-5-5",
				Slow:    "anthropic/claude-fable-5-1",
				Smol:    "anthropic/claude-haiku-5-5",
				Active:  true,
				Builtin: true,
				Roles: map[string]PresetRoleSpec{
					"default": {Model: "anthropic/claude-opus-5-5", Effort: "medium", Fallbacks: []string{"openai/gpt-6.1-sol"}},
					"slow":    {Model: "anthropic/claude-fable-5-1", Effort: "high"},
					"smol":    {Model: "anthropic/claude-haiku-5-5", Effort: "low"},
				},
			},
			{
				Name:    "Custom",
				Default: "openai/gpt-6.1-sol",
				Slow:    "openai/gpt-6-astra",
				Smol:    "openai/gpt-6-luna",
			},
		},
	}
	assertWireRoundtrip(t, want, `"builtin":true`, `"fallbacks":["openai/gpt-6.1-sol"]`)
	assertExactJSONRoundtrip(t, PresetListParams{ThreadID: "th-7"}, `{"threadId":"th-7"}`)
	assertExactJSONRoundtrip(t, PresetListParams{}, `{}`)
	assertExactJSONRoundtrip(t, PresetSetParams{ThreadID: "th-42", Name: "Deep"}, `{"threadId":"th-42","name":"Deep"}`)
	assertExactJSONRoundtrip(t, PresetSetParams{ThreadID: "th-42", Name: "Deep", Scope: PresetScopeThread}, `{"threadId":"th-42","name":"Deep","scope":"thread"}`)
	assertExactJSONRoundtrip(t, PresetSetParams{ThreadID: "th-42", Scope: PresetScopeThread, Reset: true}, `{"threadId":"th-42","scope":"thread","reset":true}`)
}

func TestPresetFourRolesAndRoleSetRoundtripAndSchema(t *testing.T) {
	t.Parallel()
	listRes := PresetListResult{
		Active:          "Balanced",
		Scope:           PresetScopeThread,
		GlobalActive:    "Balanced",
		ThreadPreset:    "Deep",
		PresetInherited: false,
		Advisor:         "anthropic/claude-fable-5-1",
		Presets: []PresetItem{
			{
				Name:    "Deep",
				Default: "anthropic/claude-fable-5-1",
				Slow:    "anthropic/claude-fable-5-1",
				Smol:    "anthropic/claude-haiku-5-5",
				Advisor: "anthropic/claude-fable-5-1",
				Active:  true,
				Builtin: true,
				Roles: map[string]PresetRoleSpec{
					PresetRoleDefault: {Model: "anthropic/claude-fable-5-1", Effort: "high"},
					PresetRoleSlow:    {Model: "anthropic/claude-fable-5-1", Effort: "high"},
					PresetRoleSmol:    {Model: "anthropic/claude-haiku-5-5", Effort: "low"},
					PresetRoleAdvisor: {Model: "anthropic/claude-fable-5-1", Effort: "medium"},
				},
			},
		},
		Roles: map[string]RoleOverrideState{
			PresetRoleDefault: {Role: PresetRoleDefault, Model: "anthropic/claude-fable-5-1", Effort: "high", Inherited: true, Scope: PresetScopeGlobal},
			PresetRoleSlow:    {Role: PresetRoleSlow, Model: "anthropic/claude-fable-5-1", Effort: "high", Inherited: true, Scope: PresetScopeGlobal},
			PresetRoleSmol:    {Role: PresetRoleSmol, Model: "openai/gpt-6-luna", Effort: "low", Inherited: false, Scope: PresetScopeThread},
			PresetRoleAdvisor: {Role: PresetRoleAdvisor, Model: "anthropic/claude-fable-5-1", Effort: "medium", Inherited: true, Scope: PresetScopeGlobal},
		},
	}
	assertWireAndSchemaRoundtrip(t, "dalgona.preset.list.result.json", listRes)
	assertWireAndSchemaRoundtrip(t, "dalgona.preset.set.result.json", listRes)

	setParams := PresetSetParams{ThreadID: "th-1", Scope: PresetScopeThread, Reset: true}
	assertWireAndSchemaRoundtrip(t, "dalgona.preset.set.params.json", setParams)

	roleSet := RoleSetParams{
		ThreadID: "th-1",
		Scope:    PresetScopeThread,
		Role:     PresetRoleAdvisor,
		Model:    "anthropic/claude-fable-5-1",
		Effort:   "high",
	}
	assertWireAndSchemaRoundtrip(t, "dalgona.role.set.params.json", roleSet)

	roleReset := RoleSetParams{
		ThreadID: "th-1",
		Scope:    PresetScopeThread,
		Role:     PresetRoleAdvisor,
		Reset:    true,
	}
	assertWireAndSchemaRoundtrip(t, "dalgona.role.set.params.json", roleReset)

	roleRes := RoleSetResult{
		Scope:     PresetScopeThread,
		ThreadID:  "th-1",
		Role:      PresetRoleAdvisor,
		Model:     "anthropic/claude-fable-5-1",
		Effort:    "medium",
		Inherited: true,
		Active:    "Balanced",
		Roles:     listRes.Roles,
	}
	assertWireAndSchemaRoundtrip(t, "dalgona.role.set.result.json", roleRes)
	roleSet.Effort, roleRes.Effort = "auto", "auto"
	assertWireAndSchemaRoundtrip(t, "dalgona.role.set.params.json", roleSet)
	assertWireAndSchemaRoundtrip(t, "dalgona.role.set.result.json", roleRes)
	assertWireAndSchemaRoundtrip(t, "dalgona.turn.effort.json", TurnEffortNotification{ThreadID: "th-1", TurnID: "turn-1", Effort: "high", Auto: true})
}

func TestUsageFourKindQuotaRoundtripAndSchema(t *testing.T) {
	t.Parallel()
	res := UsageReadResult{
		ReservePct:    10,
		TotalCostUSD:  "2.1500",
		ThreadCostUSD: "0.3500",
		Models:        []ModelSpendRow{},
		Quotas: []ProviderQuotaSnapshot{
			{
				Provider: "chatgpt",
				Account:  "ada@example.com",
				Kind:     QuotaKindWindows,
				Status:   "ok",
				Plan:     "Pro",
				UsedPct:  42.5,
				CachedAt: "2026-12-11T00:00:00Z",
				Windows: []QuotaWindow{
					{
						ID:         "5h",
						Label:      "5h",
						UsedPct:    42.5,
						HasUsedPct: true,
						ResetsAt:   "2026-12-11T05:00:00Z",
					},
					{
						ID:         "7d",
						Label:      "7d",
						UsedPct:    0,
						HasUsedPct: true,
						ResetsAt:   "2026-12-18T00:00:00Z",
					},
				},
			},
			{
				Provider: "openrouter",
				Kind:     QuotaKindBalance,
				Status:   "ok",
				UsedPct:  20,
				Balance: &QuotaBalance{
					Amount:    16,
					Used:      4,
					Limit:     20,
					HasLimit:  true,
					Currency:  "USD",
					Formatted: "$16.00 remaining",
				},
			},
			{
				Provider: "qwen",
				Kind:     QuotaKindLocalOnly,
				Status:   "localOnly",
			},
			{
				Provider: "deepseek",
				Kind:     QuotaKindUnavailable,
				Status:   "unavailable",
			},
		},
	}
	assertWireAndSchemaRoundtrip(t, "dalgona.usage.read.result.json", res)
}

func assertWireAndSchemaRoundtrip[T Encoder](t *testing.T, schema string, want T) {
	t.Helper()
	wireRaw, err := Marshal(want)
	if err != nil {
		t.Fatalf("rpc.Marshal %T: %v", want, err)
	}
	jsonRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal %T: %v", want, err)
	}
	if string(wireRaw) != string(jsonRaw) {
		t.Fatalf("%T encoder mismatch:\nwire=%s\njson=%s", want, wireRaw, jsonRaw)
	}
	if err := validateDalgona(t, schema, wireRaw); err != nil {
		t.Fatalf("%s rejected %T %s: %v", schema, want, wireRaw, err)
	}
	var got T
	if err := json.Unmarshal(wireRaw, &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("Unmarshal %T: %v", want, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T roundtrip mismatch:\ngot  %+v\nwant %+v", want, got, want)
	}
}

func TestUsageWireRoundtrip(t *testing.T) {
	assertExactJSONRoundtrip(t, UsageReadParams{ThreadID: "th-9", Refresh: true}, `{"threadId":"th-9","refresh":true}`)
	want := UsageReadResult{
		ReservePct:    10,
		TotalCostUSD:  "1.2500",
		ThreadCostUSD: "0.4200",
		Models: []ModelSpendRow{
			{
				Provider:     "anthropic",
				Model:        "claude-opus-5-5",
				InputTokens:  120000,
				OutputTokens: 15000,
				CachedTokens: 40000,
				CostUSD:      "0.7800",
			},
		},
		Quotas: []ProviderQuotaSnapshot{
			{
				Provider:  "anthropic",
				Account:   "user@example.com",
				Status:    "ok",
				UsedPct:   37.5,
				Remaining: "62.5%",
				ResetsAt:  "2026-12-11T00:00:00Z",
				CachedAt:  "2026-12-10T17:00:00Z",
			},
			{
				Provider: "deepseek",
				Status:   "unavailable",
				UsedPct:  0,
				CachedAt: "2026-12-10T17:00:00Z",
			},
		},
	}
	assertWireRoundtrip(t, want, `"reservePct":10`, `"totalCostUsd":"1.2500"`, `"threadCostUsd":"0.4200"`, `"usedPct":37.5`, `"cachedTokens":40000`)
}

func assertWireRoundtrip[T Encoder](t *testing.T, want T, needles ...string) {
	t.Helper()
	raw, err := Marshal(want)
	if err != nil {
		t.Fatalf("Marshal %T: %v", want, err)
	}
	assertValidJSONText(t, raw)
	for _, needle := range needles {
		if !strings.Contains(string(raw), needle) {
			t.Fatalf("%T JSON %s missing %s", want, raw, needle)
		}
	}
	var got T
	if decErr := json.Unmarshal(raw, &got); decErr != nil {
		t.Fatalf("Unmarshal %T: %v", want, decErr)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T roundtrip mismatch:\ngot  %+v\nwant %+v", want, got, want)
	}
}

func assertExactJSONRoundtrip[T interface {
	Encoder
	comparable
}](t *testing.T, want T, wantJSON string) {
	t.Helper()
	raw, err := Marshal(want)
	if err != nil {
		t.Fatalf("Marshal %T: %v", want, err)
	}
	if string(raw) != wantJSON {
		t.Fatalf("%T JSON = %s, want %s", want, raw, wantJSON)
	}
	var got T
	if decErr := json.Unmarshal(raw, &got); decErr != nil {
		t.Fatalf("Unmarshal %T: %v", want, decErr)
	}
	if got != want {
		t.Fatalf("%T roundtrip = %+v, want %+v", want, got, want)
	}
}

func TestEmptySlicesEncodeAsJSONArrays(t *testing.T) {
	presetRaw, err := Marshal(PresetListResult{Active: "Balanced"})
	if err != nil {
		t.Fatal(err)
	}
	if string(presetRaw) != `{"active":"Balanced","presets":[]}` {
		t.Fatalf("empty PresetListResult = %s", presetRaw)
	}
	usageRaw, err := Marshal(UsageReadResult{ReservePct: 10, TotalCostUSD: "0.0000", ThreadCostUSD: "0.0000"})
	if err != nil {
		t.Fatal(err)
	}
	if string(usageRaw) != `{"reservePct":10,"totalCostUsd":"0.0000","threadCostUsd":"0.0000","models":[],"quotas":[]}` {
		t.Fatalf("empty UsageReadResult = %s", usageRaw)
	}
}

func assertValidJSONText(t *testing.T, raw jsontext.Value) {
	t.Helper()
	if !raw.IsValid() {
		t.Fatalf("invalid JSON: %s", raw)
	}
}
