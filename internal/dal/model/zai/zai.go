package zai

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultAnthropicBaseURL  = "https://api.z.ai/api/anthropic/v1"
	DefaultCodingBaseURL     = "https://api.z.ai/api/coding/paas/v4"
	DefaultCodingIdleTimeout = 600 * time.Second
	zaiAPIKeyEnv             = "ZAI_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	zaiBaseURLEnv            = "ZAI_BASE_URL"
	emptyContentFallback     = "(empty)"
)

type Config struct {
	AnthropicBaseURL string
	CodingBaseURL    string
	APIKey           func(context.Context) (string, error)
	Client           *http.Client
	Retry            model.RetryOptions
	ContextWindows   map[string]int
}

type Provider struct {
	anthropic      *anthropic.Provider
	coding         *chatcompat.Provider
	contextWindows map[string]int
	forceCoding    bool
	codingTimeout  time.Duration
}

func New(cfg Config) *Provider {
	anthropicBase, codingBase, forceCoding := resolveEndpoints(cfg)
	codingRetry := cfg.Retry
	if codingRetry.IdleTimeout < DefaultCodingIdleTimeout {
		codingRetry.IdleTimeout = DefaultCodingIdleTimeout
	}
	anthropicClient := cloneClientWithTransform(cfg.Client, "/messages", transformAnthropicBody)
	codingClient := cloneClientWithTransform(cfg.Client, "/chat/completions", transformCodingBody)
	return &Provider{
		anthropic: anthropic.New(anthropic.Config{
			ProviderID:     "zai",
			BaseURL:        anthropicBase,
			APIKey:         cfg.APIKey,
			Client:         anthropicClient,
			Retry:          cfg.Retry,
			ContextWindows: cfg.ContextWindows,
		}),
		coding: chatcompat.New(chatcompat.Config{
			ProviderID:     "zai",
			BaseURL:        codingBase,
			APIKey:         cfg.APIKey,
			APIKeyEnv:      zaiAPIKeyEnv,
			Client:         codingClient,
			Retry:          codingRetry,
			ContextWindows: cfg.ContextWindows,
		}),
		contextWindows: cfg.ContextWindows,
		forceCoding:    forceCoding,
		codingTimeout:  codingRetry.IdleTimeout,
	}
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if !p.forceCoding && UseAnthropicRoute(req.Model) {
		return p.anthropic.Stream(ctx, req)
	}
	return p.coding.Stream(ctx, req)
}

func (p *Provider) CodingIdleTimeout() time.Duration {
	return p.codingTimeout
}

func (p *Provider) Models(ctx context.Context) ([]model.Model, error) {
	listed, err := p.coding.Models(ctx)
	if err != nil {
		return nil, err
	}
	return mergeKnownModels(listed, p.contextWindows), nil
}

func UseAnthropicRoute(modelID string) bool {
	id := strings.ToLower(strings.TrimSpace(modelID))
	return id != "glm-5.3-flash"
}

func resolveEndpoints(cfg Config) (string, string, bool) {
	anthropicBase := strings.TrimRight(cfg.AnthropicBaseURL, "/")
	codingBase := strings.TrimRight(cfg.CodingBaseURL, "/")
	envBase := strings.TrimRight(strings.TrimSpace(os.Getenv(zaiBaseURLEnv)), "/")
	forceCoding := cfg.AnthropicBaseURL == "" && cfg.CodingBaseURL != "" && envBase == ""
	if envBase != "" {
		anthropicBase, codingBase, forceCoding = applyEnvBaseURL(anthropicBase, codingBase, envBase)
	}
	return cmp.Or(anthropicBase, DefaultAnthropicBaseURL), cmp.Or(codingBase, DefaultCodingBaseURL), forceCoding
}

func applyEnvBaseURL(anthropicBase, codingBase, envBase string) (string, string, bool) {
	lower := strings.ToLower(envBase)
	if strings.Contains(lower, "/anthropic") {
		return cmp.Or(anthropicBase, envBase), cmp.Or(codingBase, deriveCodingBase(envBase)), false
	}
	if strings.Contains(lower, "/paas/v4") {
		return anthropicBase, cmp.Or(codingBase, envBase), anthropicBase == ""
	}
	if isBigModelHost(envBase) {
		return anthropicBase, cmp.Or(codingBase, envBase+"/api/coding/paas/v4"), anthropicBase == ""
	}
	return cmp.Or(anthropicBase, envBase+"/api/anthropic/v1"), cmp.Or(codingBase, envBase+"/api/coding/paas/v4"), false
}

func deriveCodingBase(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + "/api/coding/paas/v4"
}

func isBigModelHost(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "bigmodel.cn" || strings.HasSuffix(host, ".bigmodel.cn")
}

func cloneClientWithTransform(client *http.Client, suffix string, transform func([]byte) ([]byte, error)) *http.Client {
	if client == nil {
		client = model.NewHTTPClient(nil)
	}
	base := http.DefaultTransport
	if client.Transport != nil {
		base = client.Transport
	}
	cloned := *client
	cloned.Transport = &jsonTransformTransport{
		base:      base,
		suffix:    suffix,
		transform: transform,
	}
	return &cloned
}

func mergeKnownModels(listed []model.Model, overrides map[string]int) []model.Model {
	known := seededModels(overrides)
	indexByID := make(map[string]int, len(listed))
	out := make([]model.Model, 0, len(listed)+len(known))
	for _, item := range listed {
		if seed, ok := known[item.ID]; ok {
			item = applySeed(item, seed)
		}
		indexByID[item.ID] = len(out)
		out = append(out, item)
	}
	for _, id := range []string{"glm-5.2", "glm-5.3", "glm-5.3-flash", "glm-5.4"} {
		if _, exists := indexByID[id]; !exists {
			out = append(out, known[id])
		}
	}
	return out
}

func applySeed(listed, seed model.Model) model.Model {
	listed.Context = seed.Context
	listed.MaxOutput = seed.MaxOutput
	listed.Images = listed.Images || seed.Images
	listed.ToolChoice = listed.ToolChoice || seed.ToolChoice
	if len(seed.Efforts) > 0 {
		listed.Efforts = seed.Efforts
	}
	return listed
}

func seededModels(overrides map[string]int) map[string]model.Model {
	return map[string]model.Model{
		"glm-5.2": {
			ID:         "glm-5.2",
			Context:    model.ContextWindow("glm-5.2", 200000, overrides),
			MaxOutput:  131072,
			Efforts:    []string{"high", "max"},
			ToolChoice: true,
		},
		"glm-5.3": {
			ID:         "glm-5.3",
			Context:    model.ContextWindow("glm-5.3", 1000000, overrides),
			MaxOutput:  131072,
			ToolChoice: true,
		},
		"glm-5.3-flash": {
			ID:         "glm-5.3-flash",
			Context:    model.ContextWindow("glm-5.3-flash", 1000000, overrides),
			MaxOutput:  131072,
			Images:     true,
			ToolChoice: true,
		},
		"glm-5.4": {
			ID:         "glm-5.4",
			Context:    model.ContextWindow("glm-5.4", 1000000, overrides),
			MaxOutput:  131072,
			Images:     true,
			ToolChoice: true,
		},
	}
}
