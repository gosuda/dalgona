package model

import "testing"

func TestRolesResolvePublishedCatalogIDs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ provider, role, offered string }{
		{"openrouter", "default", "anthropic/claude-opus-5.5"},
		{"openrouter", "smol", "anthropic/claude-haiku-5.5"},
		{"openrouter", "slow", "anthropic/claude-fable-5.2"},
		{"google", "slow", "gemini-4-carbon"},
		{"antigravity", "slow", "gemini-4-carbon"},
		{"deepseek", "smol", "deepseek-flash"},
		{"opencode-go", "smol", "deepseek-v4.1-flash"},
		{"kimi", "smol", "k3.1-pro"},
		{"moonshot", "smol", "kimi-k3.1-pro"},
	} {
		t.Run(tc.provider+"/"+tc.role, func(t *testing.T) {
			t.Parallel()
			thread := tc.provider + "/" + Presets[tc.provider].Default
			want := tc.provider + "/" + tc.offered
			if got, warning := ResolveRole(tc.role, thread, []string{tc.offered}); got != want || warning != "" {
				t.Errorf("%s = %q (%s), want %s", tc.role, got, warning, want)
			}
		})
	}
}
