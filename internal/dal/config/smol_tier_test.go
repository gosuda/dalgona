package config_test

import (
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestSmolTierExcludesUnsignedAndUntieredProviders(t *testing.T) {
	cfg := config.Config{Roles: config.RolesConfig{Smol: "local/chosen"}}
	got := cfg.SmolTier([]string{"zai", "local", "typesafe", "google", "unknown"})
	want := []string{"local/chosen", "google/gemini-3.5-flash-lite", "zai/glm-5.3-flash"}
	if !slices.Equal(got, want) {
		t.Fatalf("signed-in tier = %q, want %q", got, want)
	}
	if got := cfg.SmolTier([]string{"unknown"}); len(got) != 0 {
		t.Fatalf("invented unsigned models: %q", got)
	}
}

func TestBuiltinSmolTierRejectsDefaultAndNamedJudgeModels(t *testing.T) {
	for _, preset := range []string{"", config.PresetBalanced, config.PresetDeep, config.PresetLight} {
		for _, judge := range []string{"llm:google/claude-haiku-5-5", "llm:google/gpt-6-luna", "llm:google/muse-ember-1.0"} {
			cfg := config.Config{Preset: preset, ApprovalDecider: config.ApprovalDeciderConfig{Decider: judge}}
			got := cfg.SmolTier([]string{"zai", "google"})
			want := []string{"google/gemini-3.5-flash-lite", "zai/glm-5.3-flash"}
			if !slices.Equal(got, want) {
				t.Errorf("preset %q, judge %q: tier = %q, want %q", preset, judge, got, want)
			}
		}
	}
}

func TestSmolOverrideReplacesOnlyActivePresetHead(t *testing.T) {
	cfg := config.Config{Preset: config.PresetBalanced, Roles: config.RolesConfig{Smol: "local/chosen"}}
	got := cfg.SmolTier([]string{"zai", "local", "google"})
	want := []string{"local/chosen", "zai/glm-5.3-flash"}
	if !slices.Equal(got, want) {
		t.Fatalf("overridden preset = %q, want %q", got, want)
	}
}
