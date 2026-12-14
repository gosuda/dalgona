package compat

import (
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultMoonshotBaseURL = "https://api.moonshot.ai/v1"
	moonshotBaseURLEnv     = "MOONSHOT_BASE_URL"
	moonshotAPIKeyEnv      = "MOONSHOT_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	moonshotK3OutputCap    = 131072
)

func NewMoonshot(cfg ProviderConfig) *Router {
	const id = "moonshot"
	baseURL := resolveBaseURL(cfg.BaseURL, moonshotBaseURLEnv, DefaultMoonshotBaseURL)
	keyFn := resolveKeyFunc(cfg.APIKey, moonshotAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)
	client := WrapClient(cfg.Client, &Transport{
		TransformBody: transformMoonshotBody,
	})
	backend := chatcompat.New(chatcompat.Config{
		ProviderID:     id,
		BaseURL:        baseURL,
		APIKey:         keyFn,
		APIKeyEnv:      moonshotAPIKeyEnv,
		Client:         client,
		Retry:          retry,
		ContextWindows: cfg.ContextWindows,
	})
	return NewRouter(RouterConfig{
		ProviderID:     id,
		DefaultWire:    WireChatCompat,
		ChatCompat:     backend,
		ListWire:       WireChatCompat,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		Catalog: Catalog{
			Seeded:         moonshotSeededModels(),
			Enrich:         enrichMoonshotModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func transformMoonshotBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if err := ValidateInlineOnlyImages(obj); err != nil {
		return nil, err
	}
	if err := applyKimiThinking(obj, meta.Request.Model, meta.Request.Reasoning); err != nil {
		return nil, err
	}
	if isKimiK3Model(meta.Request.Model) {
		if err := clampMoonshotOutputFields(obj); err != nil {
			return nil, err
		}
	}
	return MarshalJSONObject(obj)
}

func clampMoonshotOutputFields(obj JSONObject) error {
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		if val, ok := obj.Int(field); ok && val > moonshotK3OutputCap {
			if err := obj.Set(field, moonshotK3OutputCap); err != nil {
				return err
			}
		}
	}
	return nil
}

func moonshotSeededModels() []model.Model {
	k2Efforts := []string{"minimal", "low", "medium", "high"}
	k3Efforts := []string{"low", "medium", "high", "xhigh"}
	return []model.Model{
		{
			ID:         "kimi-k2.7-code",
			Context:    262144,
			MaxOutput:  moonshotK3OutputCap,
			Efforts:    k2Efforts,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "kimi-k3",
			Context:    1048576,
			MaxOutput:  moonshotK3OutputCap,
			Efforts:    k3Efforts,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "kimi-k3.1-pro",
			Context:    1048576,
			MaxOutput:  moonshotK3OutputCap,
			Efforts:    k3Efforts,
			ToolChoice: true,
			Images:     true,
		},
	}
}

func enrichMoonshotModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if isKimiK3Model(lower) {
		if item.MaxOutput == 0 || item.MaxOutput > moonshotK3OutputCap {
			item.MaxOutput = moonshotK3OutputCap
		}
		item.Images = true
	}
	if containsAnyLower(lower, "k2.5", "k2.6", "k2.7", "vision", "-vl") {
		item.Images = true
	}
	return item
}
