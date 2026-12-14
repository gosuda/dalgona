package compat

import (
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	DefaultKimiBaseURL = "https://api.kimi.ai/coding/v1"
	kimiBaseURLEnv     = "KIMI_BASE_URL"
	kimiAPIKeyEnv      = "KIMI_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	kimiK3MaxOutput    = 131072
	kimiCodingMaxOut   = 32768
)

func NewKimi(cfg ProviderConfig) *Router {
	const id = "kimi"
	baseURL := resolveBaseURL(cfg.BaseURL, kimiBaseURLEnv, DefaultKimiBaseURL)
	keyFn := resolveKeyFunc(cfg.APIKey, kimiAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)
	client := WrapClient(cfg.Client, &Transport{
		Before:        kimiBefore,
		TransformBody: transformKimiBody,
	})
	backend := chatcompat.New(chatcompat.Config{
		BaseURL:        baseURL,
		APIKey:         keyFn,
		APIKeyEnv:      kimiAPIKeyEnv,
		Client:         client,
		Retry:          retry,
		ContextWindows: cfg.ContextWindows,
		ProviderID:     id,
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
			Seeded:         kimiSeededModels(),
			Enrich:         enrichKimiModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func kimiBefore(req *http.Request, _ RequestMeta) error {
	for key, val := range oauth.KimiHeaders() {
		if req.Header.Get(key) == "" {
			req.Header.Set(key, val)
		}
	}
	return nil
}

func transformKimiBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if err := ValidateInlineOnlyImages(obj); err != nil {
		return nil, err
	}
	if meta.SessionID != "" {
		if _, has := obj.String("prompt_cache_key"); !has {
			if err := obj.Set("prompt_cache_key", meta.SessionID); err != nil {
				return nil, err
			}
		}
	}
	if err := applyKimiThinking(obj, meta.Request.Model, meta.Request.Reasoning); err != nil {
		return nil, err
	}
	return MarshalJSONObject(obj)
}

func applyKimiThinking(obj JSONObject, modelID, reasoning string) error {
	if isKimiK3Model(modelID) {
		if isReasoningDisabled(reasoning) {
			obj.Delete("reasoning_effort")
		}
		return nil
	}
	obj.Delete("reasoning_effort")
	return obj.SetThinkingType(!isReasoningDisabled(reasoning))
}

func isKimiK3Model(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return lower == "k3" || hasAnyPrefixLower(lower, "k3-", "k3.", "kimi-k3")
}

func kimiSeededModels() []model.Model {
	k2Efforts := []string{"minimal", "low", "medium", "high"}
	k3Efforts := []string{"low", "medium", "high", "xhigh"}
	return []model.Model{
		{
			ID:         "kimi-for-coding",
			Context:    262144,
			MaxOutput:  kimiCodingMaxOut,
			Efforts:    k2Efforts,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "k3",
			Context:    1048576,
			MaxOutput:  kimiK3MaxOutput,
			Efforts:    k3Efforts,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "k3.1-pro",
			Context:    1048576,
			MaxOutput:  kimiK3MaxOutput,
			Efforts:    k3Efforts,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "kimi-k2.5",
			Context:    262144,
			MaxOutput:  98304,
			Efforts:    k2Efforts,
			ToolChoice: true,
			Images:     true,
		},
	}
}

func enrichKimiModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if isKimiK3Model(lower) {
		if item.MaxOutput == 0 || item.MaxOutput > kimiK3MaxOutput {
			item.MaxOutput = kimiK3MaxOutput
		}
		item.Images = true
	}
	if strings.HasPrefix(lower, "kimi-for-coding") && item.MaxOutput == 0 {
		item.MaxOutput = kimiCodingMaxOut
	}
	if strings.Contains(lower, "k2.5") {
		item.Images = true
	}
	return item
}
