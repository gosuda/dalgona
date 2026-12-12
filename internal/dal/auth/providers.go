package auth

import (
	"maps"
	"os"
	"slices"
	"strings"
)

type providerEnvSpec struct {
	oauthEnvs  []string
	apiKeyEnvs []string
}

var providerEnvRegistry = map[string]providerEnvSpec{
	"antigravity": {},
	"anthropic":   {apiKeyEnvs: []string{"ANTHROPIC_API_KEY"}},
	"chatgpt":     {},
	"commandcode": {apiKeyEnvs: []string{"COMMAND_CODE_API_KEY", "COMMANDCODE_API_KEY"}},
	"copilot":     {},
	"cursor":      {},
	"deepseek":    {apiKeyEnvs: []string{"DEEPSEEK_API_KEY"}},
	"devin":       {apiKeyEnvs: []string{"DEVIN_API_KEY"}},
	"google":      {apiKeyEnvs: []string{"GEMINI_API_KEY"}},
	"kimi":        {apiKeyEnvs: []string{"KIMI_API_KEY"}},
	"minimax":     {apiKeyEnvs: []string{"MINIMAX_CODE_API_KEY", "MINIMAX_API_KEY"}},
	"moonshot":    {apiKeyEnvs: []string{"MOONSHOT_API_KEY"}},
	"muse-code":   {apiKeyEnvs: []string{"META_API_KEY"}},
	"openai":      {apiKeyEnvs: []string{"OPENAI_API_KEY"}},
	"opencode-go": {apiKeyEnvs: []string{"OPENCODE_API_KEY"}},
	"openrouter":  {apiKeyEnvs: []string{"OPENROUTER_API_KEY"}},
	"qwen":        {apiKeyEnvs: []string{"ALIBABA_TOKEN_PLAN_API_KEY", "BAILIAN_TOKEN_PLAN_API_KEY", "DASHSCOPE_API_KEY"}},
	"xai":         {oauthEnvs: []string{"XAI_OAUTH_TOKEN"}, apiKeyEnvs: []string{"XAI_API_KEY"}},
	"zai":         {apiKeyEnvs: []string{"ZAI_API_KEY"}},
	"sandbox0":    {apiKeyEnvs: []string{"SANDBOX0_TOKEN"}},
}

func APIKeyProviders() []string {
	return []string{
		"anthropic",
		"commandcode",
		"deepseek",
		"devin",
		"google",
		"kimi",
		"minimax",
		"moonshot",
		"muse-code",
		"openai",
		"opencode-go",
		"openrouter",
		"qwen",
		"xai",
		"zai",
	}
}

func OAuthProviders() []string {
	return []string{
		"antigravity",
		"anthropic",
		"chatgpt",
		"copilot",
		"cursor",
		"devin",
		"kimi",
		"muse-code",
		"openrouter",
		"xai",
		"zai",
	}
}

func RunnerServices() []string {
	return []string{"cloudflare", "sandbox0", "sprites"}
}

func Providers() []string {
	ids := make(map[string]struct{}, len(APIKeyProviders())+len(OAuthProviders()))
	for _, id := range slices.Concat(APIKeyProviders(), OAuthProviders()) {
		ids[id] = struct{}{}
	}
	return slices.Sorted(maps.Keys(ids))
}

func ProviderEnvNames(provider string) []string {
	id := strings.ToLower(strings.TrimSpace(provider))
	if id == "" {
		return nil
	}
	if spec, ok := providerEnvRegistry[id]; ok {
		return slices.Concat(spec.oauthEnvs, spec.apiKeyEnvs)
	}
	return []string{synthesizedEnvKey(id)}
}

func EnvAuthenticatedProviders() []string {
	return envAuthenticatedProviders(os.Getenv)
}

func AuthenticatedProviders(store *Store) []string {
	if store == nil {
		return EnvAuthenticatedProviders()
	}
	seen := make(map[string]struct{})
	for _, entry := range store.Entries() {
		seen[entry.ID] = struct{}{}
	}
	for _, id := range Providers() {
		if len(store.EnvCredentials(id, "")) > 0 {
			seen[id] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func envAuthenticatedProviders(lookup func(string) string) []string {
	var out []string
	for _, id := range Providers() {
		if len(resolveEnvCredentials(lookup, id, "")) > 0 {
			out = append(out, id)
		}
	}
	return out
}

func synthesizedEnvKey(provider string) string {
	return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(provider)) + "_API_KEY"
}
