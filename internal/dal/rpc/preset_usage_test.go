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
