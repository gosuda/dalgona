package auth_test

import (
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestBuiltinProviderRegistryCoversChatAndDecisionProviders(t *testing.T) {
	want := []string{
		"anthropic", "antigravity", "baseten", "chatgpt", "cloudflare-workers-ai", "commandcode", "copilot", "cursor",
		"deepseek", "devin", "google", "inception", "kimi", "liquid", "minimax", "moonshot", "muse-code",
		"nace", "openai", "opencode-go", "openrouter", "perplexity", "qwen", "subq", "typesafe", "xai", "zai",
	}
	got := auth.Providers()
	if !slices.Equal(got, want) {
		t.Fatalf("Providers() = %v, want %v", got, want)
	}
	for _, id := range []string{"devin", "deepseek", "opencode-go", "commandcode", "minimax", "qwen", "kimi", "moonshot"} {
		if !slices.Contains(auth.APIKeyProviders(), id) {
			t.Errorf("APIKeyProviders() missing %q", id)
		}
	}
	for _, id := range []string{"openrouter", "kimi"} {
		if !slices.Contains(auth.OAuthProviders(), id) {
			t.Errorf("OAuthProviders() missing %q", id)
		}
	}
}

func TestStoreEnvCredentialsMultiEnvAndIsolation(t *testing.T) {
	t.Setenv("XAI_OAUTH_TOKEN", "xai-oauth-tok")
	t.Setenv("XAI_API_KEY", "xai-api-key")
	t.Setenv("ALIBABA_TOKEN_PLAN_API_KEY", "qwen-intl")
	t.Setenv("BAILIAN_TOKEN_PLAN_API_KEY", "qwen-cn")
	t.Setenv("DASHSCOPE_API_KEY", "qwen-dash")
	t.Setenv("MINIMAX_CODE_API_KEY", "mm-code")
	t.Setenv("MINIMAX_API_KEY", "mm-std")
	t.Setenv("COMMAND_CODE_API_KEY", "cc-primary")
	t.Setenv("COMMANDCODE_API_KEY", "cc-alt")
	t.Setenv("KIMI_API_KEY", "kimi-secret")
	t.Setenv("MOONSHOT_API_KEY", "")

	store := loadStore(t, t.TempDir())
	assertXAIEnvCredentials(t, store)
	assertOrderedEnvKeys(t, store, "qwen", []string{"qwen-intl", "qwen-cn", "qwen-dash"})
	assertOrderedEnvKeys(t, store, "minimax", []string{"mm-code", "mm-std"})
	assertOrderedEnvKeys(t, store, "commandcode", []string{"cc-primary", "cc-alt"})
	assertKimiMoonshotIsolation(t, store)
}

func assertXAIEnvCredentials(t *testing.T, store *auth.Store) {
	t.Helper()
	creds := store.EnvCredentials("xai", "")
	if len(creds) != 2 {
		t.Fatalf("xai EnvCredentials = %+v, want 2 credentials", creds)
	}
	if creds[0].Type != "oauth" || creds[0].Access != "xai-oauth-tok" {
		t.Fatalf("xai creds[0] = %+v, want oauth", creds[0])
	}
	if creds[1].Type != "api_key" || creds[1].Key != "xai-api-key" {
		t.Fatalf("xai creds[1] = %+v, want api_key", creds[1])
	}
}

func assertOrderedEnvKeys(t *testing.T, store *auth.Store, provider string, want []string) {
	t.Helper()
	creds := store.EnvCredentials(provider, "")
	if len(creds) != len(want) {
		t.Fatalf("%s EnvCredentials = %+v, want %d keys", provider, creds, len(want))
	}
	for i, key := range want {
		if creds[i].Type != "api_key" || creds[i].Key != key {
			t.Fatalf("%s creds[%d] = %+v, want key %q", provider, i, creds[i], key)
		}
	}
}

func assertKimiMoonshotIsolation(t *testing.T, store *auth.Store) {
	t.Helper()
	if creds := store.EnvCredentials("moonshot", ""); len(creds) != 0 {
		t.Fatalf("moonshot leaked KIMI_API_KEY: %+v", creds)
	}
	t.Setenv("KIMI_API_KEY", "")
	t.Setenv("MOONSHOT_API_KEY", "moonshot-secret")
	if creds := store.EnvCredentials("kimi", ""); len(creds) != 0 {
		t.Fatalf("kimi leaked MOONSHOT_API_KEY: %+v", creds)
	}
	assertOrderedEnvKeys(t, store, "moonshot", []string{"moonshot-secret"})
}

func TestAuthenticatedProvidersCombinesStoredAndEnv(t *testing.T) {
	clearBuiltinEnvKeys(t)
	t.Setenv("DEEPSEEK_API_KEY", "ds-env-key")
	t.Setenv("CHATGPT_API_KEY", "should-be-ignored")

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "ant-tok"})
	got := auth.AuthenticatedProviders(store)
	want := []string{"anthropic", "deepseek"}
	if !slices.Equal(got, want) {
		t.Fatalf("AuthenticatedProviders(store) = %v, want %v", got, want)
	}
	envOnly := auth.AuthenticatedProviders(nil)
	if !slices.Equal(envOnly, []string{"deepseek"}) {
		t.Fatalf("AuthenticatedProviders(nil) = %v, want [deepseek]", envOnly)
	}
}

func clearBuiltinEnvKeys(t *testing.T) {
	t.Helper()
	for _, id := range auth.Providers() {
		for _, env := range auth.ProviderEnvNames(id) {
			t.Setenv(env, "")
		}
	}
}
