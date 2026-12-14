package agent

import (
	"strings"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func TestMentionUsesProviderRowWithoutNamedPreset(t *testing.T) {
	t.Parallel()
	for provider, row := range model.Presets {
		t.Run(provider, func(t *testing.T) {
			h := newHarness(t, withCatalog(t), func(h *harness) {
				h.cfg.Config.Model = provider + "/" + row.Default
				if err := h.cfg.Auth.SetAPIKey(provider, "sk-catalog-test-key-0001"); err != nil {
					t.Fatal(err)
				}
			})
			thread := h.start()
			h.host.cacheModels(provider, []model.Model{{ID: row.Default}, {ID: row.Smol}, {ID: row.Slow}}, time.Time{})
			for role, id := range map[string]string{"default": row.Default, "smol": row.Smol, "slow": row.Slow, "advisor": row.Slow} {
				if got, reason := h.host.mentionedModel(t.Context(), thread.ID(), role); got != provider+"/"+id || reason != "" {
					t.Errorf("@%s = %q (%s), want %s/%s", role, got, reason, provider, id)
				}
			}
		})
	}
}

func TestMentionProviderRowYieldsToPresetThenOverride(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t), testPresetConfig)
	thread := h.start()
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-6-luna"}, {ID: "gpt-focus-smol"}, {ID: "gpt-child"}}, time.Time{})
	check := func(want string) {
		t.Helper()
		if got, reason := h.host.mentionedModel(t.Context(), thread.ID(), "smol"); got != want || reason != "" {
			t.Errorf("@smol = %q (%s), want %s", got, reason, want)
		}
	}
	check("openai/gpt-6-luna")
	if err := thread.SetPreset(t.Context(), "Focus", false, "focus"); err != nil {
		t.Fatal(err)
	}
	check("openai/gpt-focus-smol")
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/gpt-child", Operation: "child"}); err != nil {
		t.Fatal(err)
	}
	check("openai/gpt-child")
}

func TestMentionMissingTierRequiresLoadedThreadModel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t, "gpt-6-luna"))
	thread := h.start()
	if got, reason := h.host.mentionedModel(t.Context(), thread.ID(), "smol"); got != "" || !strings.Contains(reason, "catalog is not loaded") {
		t.Fatalf("unloaded catalog: %q (%s)", got, reason)
	}
	effortCatalog(h)
	if got, reason := h.host.mentionedModel(t.Context(), thread.ID(), "smol"); got != "openai/gpt-test" || reason != "" {
		t.Fatalf("missing tier: %q (%s)", got, reason)
	}
	h.host.cacheModels("openai", nil, time.Time{})
	if got, reason := h.host.mentionedModel(t.Context(), thread.ID(), "smol"); got != "" || !strings.Contains(reason, "not in the model catalog") {
		t.Fatalf("empty catalog: %q (%s)", got, reason)
	}
}
