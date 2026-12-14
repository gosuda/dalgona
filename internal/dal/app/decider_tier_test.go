package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestJudgeUsesSignedInFlashAfterPrimaryAndConfiguredSmolFail(t *testing.T) {
	const flash = "gemini-3.5-flash-lite"
	catalog := &judgeCatalog{answers: []string{flash}, configure: func(cfg *config.Config) {
		cfg.Providers["google"] = cfg.Providers["local"]
	}}
	j := catalog.judges(t, "llm:local/primary", "local/chosen")
	result, err := askJudge(t, t.Context(), j, "")
	if err != nil || result.Model != "google/"+flash || !strings.HasPrefix(result.Fallback, "llm:local/primary:") {
		t.Fatalf("missing Google smol fallback: %+v, %v", result, err)
	}
	catalog.requireRequests(t, false, "primary", "chosen", flash)
}

func reviewTier(cfg *config.Config) {
	cfg.Preset = "Review"
	cfg.Presets = map[string]config.PresetSpec{"Review": {Roles: map[string]config.PresetRoleSpec{
		"smol": {Model: "local/preset", Fallbacks: []string{"missing/no-key", "LOCAL/PRIMARY", "local/chosen", "local/second", "local/first", "local/unused"}},
	}}}
}

func TestJudgePreservesUserSmolOrderWithoutRetriesOrRequestsAfterSuccess(t *testing.T) {
	catalog := &judgeCatalog{answers: []string{"first", "unused"}, configure: reviewTier}
	j := catalog.judges(t, "llm:local/primary", "local/chosen")
	result, err := askJudge(t, t.Context(), j, "")
	if err != nil || result.Model != "local/first" {
		t.Fatalf("wrong user preset fallback: %+v, %v", result, err)
	}
	catalog.requireRequests(t, false, "primary", "chosen", "second", "first")
}

func TestSelectedSmolKeepsPrimaryCooldownAcrossDecisions(t *testing.T) {
	catalog := &judgeCatalog{answers: []string{"second"}, configure: reviewTier}
	j := catalog.judges(t, "llm:smol", "local/chosen")
	for range 2 {
		result, err := askJudge(t, t.Context(), j, "")
		if err != nil || result.Model != "local/second" {
			t.Fatalf("smol selection = %+v, %v", result, err)
		}
	}
	catalog.requireRequests(t, false, "chosen", "PRIMARY", "second", "PRIMARY", "second")
}

func TestDeciderPickerListsOnlyUsableSmolModelsInTierOrder(t *testing.T) {
	catalog := &judgeCatalog{configure: reviewTier}
	j := catalog.judges(t, "llm:local/primary", "local/chosen")
	conn := decisionRPC(t, j.roles.current())
	var list rpc.DeciderListResponse
	if err := conn.Call(t.Context(), rpc.MethodDeciderList, struct{}{}, &list); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range list.Candidates {
		if strings.HasPrefix(row.Spec, "llm:") && row.Spec != "llm:smol" {
			if !row.Authenticated || row.Provider != "local" {
				t.Fatalf("unusable candidate: %+v", row)
			}
			got = append(got, row.Spec)
		}
	}
	want := []string{"llm:local/chosen", "llm:LOCAL/PRIMARY", "llm:local/second", "llm:local/first", "llm:local/unused"}
	if !slices.Equal(got, want) {
		t.Fatalf("picker models = %q, want %q", got, want)
	}
}
