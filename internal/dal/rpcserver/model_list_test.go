package rpcserver

import (
	"reflect"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type listedModel struct {
	ID            string   `json:"id"`
	Provider      string   `json:"provider"`
	ContextWindow int      `json:"contextWindow"`
	Presets       []string `json:"presets"`
}

func listedModelByID(t *testing.T, models []listedModel, id string) listedModel {
	t.Helper()
	for _, item := range models {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("model/list has no %s: %+v", id, models)
	return listedModel{}
}

func TestModelListCarriesContextAndPresets(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	recordRequestsListing(t, r, `{"data":[{"id":"gpt-6.2-sol"},{"id":"gpt-test"}]}`)
	r.cfg.Config.Models = map[string]config.ModelSpec{"openai/gpt-test": {ContextWindow: 50000}}
	reopen(t, r)
	c := r.connect()
	var response struct {
		Data []listedModel `json:"data"`
	}
	c.ok("model/list", map[string]any{}, &response)
	sol := listedModelByID(t, response.Data, "openai/gpt-6.2-sol")
	want := listedModel{ID: "openai/gpt-6.2-sol", Provider: "openai", ContextWindow: 128000, Presets: []string{"default"}}
	if !reflect.DeepEqual(sol, want) {
		t.Fatalf("openai/gpt-6.2-sol = %+v, want %+v", sol, want)
	}
	test := listedModelByID(t, response.Data, "openai/gpt-test")
	if test.ContextWindow != 50000 || len(test.Presets) != 0 {
		t.Fatalf("openai/gpt-test = %+v, want context 50000 and no presets", test)
	}
}

func TestPresetReadersAgreeWithProviderTable(t *testing.T) {
	for provider, row := range model.Presets {
		t.Run(provider, func(t *testing.T) {
			balanced := config.BuiltinPresets(provider)[0]
			if got := (config.Config{}).SmolTier([]string{provider}); !slices.Equal(got, []string{provider + "/" + row.Smol}) {
				t.Errorf("decision tier = %v, want %s/%s", got, provider, row.Smol)
			}
			checkPresetRoles(t, provider, row, balanced)
		})
	}
}

func checkPresetRoles(t *testing.T, provider string, row model.Preset, balanced config.PresetSpec) {
	t.Helper()
	for role, id := range map[string]string{"default": row.Default, "smol": row.Smol, "slow": row.Slow, "advisor": row.Slow} {
		want := provider + "/" + id
		if got, ok := balanced.ResolveRole(role); !ok || got.Model != want {
			t.Errorf("Balanced %s = %q, want %q", role, got.Model, want)
		}
		thread := provider + "/thread"
		if role == "default" {
			thread = want
		}
		if got, line := model.ResolveRole(role, thread, []string{"other", id}); got != want || line != "" {
			t.Errorf("thread %s = %q (%s), want %q", role, got, line, want)
		}
		if role != "advisor" && !slices.Contains(presetRoles(want), role) {
			t.Errorf("model/list missing %s for %s", role, want)
		}
	}
}
