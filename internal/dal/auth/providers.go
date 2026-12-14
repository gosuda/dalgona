package auth

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
)

const (
	WorkersAI        = "cloudflare-workers-ai"
	WorkersAIKeyHint = "Account ID, a colon, then the API token"
)

var ErrInvalidWorkersAIKey = fmt.Errorf("%s", "Enter the account ID, a colon, then the API token")

var workersAccountID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type providerEnvSpec struct {
	oauthEnvs  []string
	apiKeyEnvs []string
}

var providerEnvRegistry = map[string]providerEnvSpec{
	"antigravity": {},
	"anthropic":   {apiKeyEnvs: []string{"ANTHROPIC_API_KEY"}},
	"baseten":     {apiKeyEnvs: []string{"BASETEN_API_KEY"}},
	"chatgpt":     {},
	WorkersAI:     {apiKeyEnvs: []string{"CLOUDFLARE_ACCOUNT_ID", "CLOUDFLARE_API_TOKEN"}},
	"commandcode": {apiKeyEnvs: []string{"COMMAND_CODE_API_KEY", "COMMANDCODE_API_KEY"}},
	"copilot":     {},
	"cursor":      {},
	"deepseek":    {apiKeyEnvs: []string{"DEEPSEEK_API_KEY"}},
	"devin":       {apiKeyEnvs: []string{"DEVIN_API_KEY"}},
	"google":      {apiKeyEnvs: []string{"GEMINI_API_KEY"}},
	"inception":   {apiKeyEnvs: []string{"INCEPTION_API_KEY"}},
	"kimi":        {apiKeyEnvs: []string{"KIMI_API_KEY"}},
	"liquid":      {apiKeyEnvs: []string{"LIQUID_API_KEY"}},
	"minimax":     {apiKeyEnvs: []string{"MINIMAX_CODE_API_KEY", "MINIMAX_API_KEY"}},
	"moonshot":    {apiKeyEnvs: []string{"MOONSHOT_API_KEY"}},
	"muse-code":   {apiKeyEnvs: []string{"META_API_KEY"}},
	"nace":        {apiKeyEnvs: []string{"NACE_API_KEY"}},
	"openai":      {apiKeyEnvs: []string{"OPENAI_API_KEY"}},
	"opencode-go": {apiKeyEnvs: []string{"OPENCODE_API_KEY"}},
	"openrouter":  {apiKeyEnvs: []string{"OPENROUTER_API_KEY"}},
	"perplexity":  {apiKeyEnvs: []string{"PERPLEXITY_API_KEY"}},
	"qwen":        {apiKeyEnvs: []string{"ALIBABA_TOKEN_PLAN_API_KEY", "BAILIAN_TOKEN_PLAN_API_KEY", "DASHSCOPE_API_KEY"}},
	"subq":        {apiKeyEnvs: []string{"SUBQ_API_KEY"}},
	"typesafe":    {apiKeyEnvs: []string{"TYPESAFE_API_KEY"}},
	"xai":         {oauthEnvs: []string{"XAI_OAUTH_TOKEN"}, apiKeyEnvs: []string{"XAI_API_KEY"}},
	"zai":         {apiKeyEnvs: []string{"ZAI_API_KEY"}},
	"sandbox0":    {apiKeyEnvs: []string{"SANDBOX0_TOKEN"}},
}

func APIKeyProviders() []string {
	return []string{
		"anthropic",
		"baseten",
		"cloudflare-workers-ai",
		"commandcode",
		"deepseek",
		"devin",
		"google",
		"inception",
		"kimi",
		"liquid",
		"minimax",
		"moonshot",
		"muse-code",
		"nace",
		"openai",
		"opencode-go",
		"openrouter",
		"perplexity",
		"qwen",
		"subq",
		"typesafe",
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

func validWorkersAIFields(account, token string) bool {
	return workersAccountID.MatchString(account) && strings.TrimSpace(token) != "" && !strings.ContainsAny(token, "\r\n")
}

func ParseWorkersAIKey(key string) (string, string, error) {
	account, token, _ := strings.Cut(key, ":")
	if !validWorkersAIFields(account, token) {
		return "", "", errors.New("enter the account ID, a colon, then the API token")
	}
	return account, token, nil
}

func workersEnvCredentials(lookup func(string) string) []Credential {
	account := strings.TrimSpace(lookup("CLOUDFLARE_ACCOUNT_ID"))
	token := strings.TrimSpace(lookup("CLOUDFLARE_API_TOKEN"))
	if !validWorkersAIFields(account, token) {
		return nil
	}
	return []Credential{{Type: "api_key", Key: account + ":" + token, Source: "env"}}
}

func synthesizedEnvKey(provider string) string {
	return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(provider)) + "_API_KEY"
}
