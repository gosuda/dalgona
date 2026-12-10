package zai

import (
	"cmp"
	"context"
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultAnthropicBaseURL = "https://api.z.ai/api/anthropic/v1"
	DefaultCodingBaseURL    = "https://api.z.ai/api/coding/paas/v4"
	zaiAPIKeyEnv            = "ZAI_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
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
}

func New(cfg Config) *Provider {
	anthropicBase := cmp.Or(cfg.AnthropicBaseURL, DefaultAnthropicBaseURL)
	codingBase := cmp.Or(cfg.CodingBaseURL, DefaultCodingBaseURL)
	return &Provider{
		anthropic: anthropic.New(anthropic.Config{
			BaseURL:        anthropicBase,
			APIKey:         cfg.APIKey,
			Client:         cfg.Client,
			Retry:          cfg.Retry,
			ContextWindows: cfg.ContextWindows,
		}),
		coding: chatcompat.New(chatcompat.Config{
			BaseURL:        codingBase,
			APIKey:         cfg.APIKey,
			APIKeyEnv:      zaiAPIKeyEnv,
			Client:         cfg.Client,
			Retry:          cfg.Retry,
			ContextWindows: cfg.ContextWindows,
		}),
		contextWindows: cfg.ContextWindows,
	}
}

func (p *Provider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if UseAnthropicRoute(req.Model) {
		return p.anthropic.Stream(ctx, req)
	}
	return p.coding.Stream(ctx, req)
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
	if id == "glm-5.3-flash" {
		return false
	}
	return id == "glm-5.2" || id == "glm-5.3" || id == "glm-5.4" || strings.HasPrefix(id, "glm-5.4[")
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
