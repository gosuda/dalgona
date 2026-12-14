package compat

import (
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultQwenIntlBaseURL          = "https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1"
	DefaultQwenCNBaseURL            = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	DefaultQwenDashScopeIntlBaseURL = "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"
	qwenBaseURLEnv                  = "QWEN_BASE_URL"
	qwenAlibabaTokenPlanKeyEnv      = "ALIBABA_TOKEN_PLAN_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	qwenBailianTokenPlanKeyEnv      = "BAILIAN_TOKEN_PLAN_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	qwenDashScopeKeyEnv             = "DASHSCOPE_API_KEY"          //nolint:gosec // G101: environment variable name, not a credential value
)

func ResolveQwenBaseURL(explicit string, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if trimmed := strings.TrimRight(strings.TrimSpace(explicit), "/"); trimmed != "" {
		return trimmed
	}
	if override := strings.TrimRight(strings.TrimSpace(getenv(qwenBaseURLEnv)), "/"); override != "" {
		return override
	}
	if strings.TrimSpace(getenv(qwenAlibabaTokenPlanKeyEnv)) != "" {
		return DefaultQwenIntlBaseURL
	}
	if strings.TrimSpace(getenv(qwenBailianTokenPlanKeyEnv)) != "" {
		return DefaultQwenCNBaseURL
	}
	if strings.TrimSpace(getenv(qwenDashScopeKeyEnv)) != "" {
		return DefaultQwenDashScopeIntlBaseURL
	}
	return DefaultQwenIntlBaseURL
}

func NewQwen(cfg ProviderConfig) *Router {
	const id = "qwen"
	baseURL := ResolveQwenBaseURL(cfg.BaseURL, os.Getenv)
	keyFn := resolveKeyFunc(cfg.APIKey, qwenAlibabaTokenPlanKeyEnv, qwenBailianTokenPlanKeyEnv, qwenDashScopeKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)
	client := WrapClient(cfg.Client, &Transport{
		TransformBody: transformQwenBody,
	})
	backend := chatcompat.New(chatcompat.Config{
		ProviderID:     id,
		BaseURL:        baseURL,
		APIKey:         keyFn,
		APIKeyEnv:      qwenAlibabaTokenPlanKeyEnv,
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
			Seeded:         qwenSeededModels(),
			Filter:         isQwenChatModel,
			Enrich:         enrichQwenModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func transformQwenBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if err := applyQwenThinking(obj, meta.Request.Model, meta.Request.Reasoning); err != nil {
		return nil, err
	}
	return MarshalJSONObject(obj)
}

func applyQwenThinking(obj JSONObject, modelID, reasoning string) error {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	enabled := !isReasoningDisabled(reasoning)
	if lower == "qwen3.8-max-preview" {
		obj.Delete("reasoning_effort")
		return obj.Set("enable_thinking", true)
	}
	if !qwenUsesHybridEffort(lower) {
		obj.Delete("reasoning_effort")
		return obj.Set("enable_thinking", enabled)
	}
	if err := obj.Set("enable_thinking", enabled); err != nil {
		return err
	}
	if !enabled {
		obj.Delete("reasoning_effort")
		return nil
	}
	return obj.Set("reasoning_effort", clampEffortToLadder(reasoning, qwenEffortLadder(lower)))
}

func qwenUsesHybridEffort(lowerModel string) bool {
	switch lowerModel {
	case "qwen3.8-max", "qwen3.8-flash", "qwen4-max", "qwen4-max-preview", "qwen4.0-max-preview":
		return true
	default:
		return false
	}
}

func qwenEffortLadder(lowerModel string) []string {
	switch lowerModel {
	case "qwen4-max":
		return []string{"low", "high", "xhigh"}
	case "qwen4-max-preview", "qwen4.0-max-preview", "qwen3.8-max":
		return []string{"low", "medium", "xhigh"}
	case "qwen3.8-max-preview":
		return []string{"low", "high", "xhigh"}
	default:
		return []string{"minimal", "low", "medium", "high"}
	}
}

func isQwenChatModel(item model.Model) bool {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if lower == "" {
		return false
	}
	return !hasAnyPrefixLower(lower,
		"fun-asr", "happyhorse-", "qwen-audio-", "qwen-image-", "text-embedding-", "wan2.7-",
	)
}

func enrichQwenModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if len(item.Efforts) == 0 && strings.HasPrefix(lower, "qwen") {
		item.Efforts = slices.Clone(qwenEffortLadder(lower))
	}
	if hasAnyPrefixLower(lower, "qwen4-max", "qwen4.0-max", "qwen3.8-") {
		item.Images = true
	}
	return item
}

func qwenSeededModels() []model.Model {
	fourTier := []string{"minimal", "low", "medium", "high"}
	return []model.Model{
		{
			ID:         "qwen4-max",
			Context:    1000000,
			MaxOutput:  262144,
			Efforts:    []string{"low", "high", "xhigh"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen4-max-preview",
			Context:    1000000,
			MaxOutput:  393216,
			Efforts:    []string{"low", "medium", "xhigh"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen3.8-max",
			Context:    1000000,
			MaxOutput:  131072,
			Efforts:    []string{"low", "medium", "xhigh"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen3.8-max-preview",
			Context:    983616,
			MaxOutput:  131072,
			Efforts:    []string{"low", "high", "xhigh"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen3.8-flash",
			Context:    1000000,
			MaxOutput:  131072,
			Efforts:    fourTier,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen3.7-max",
			Context:    1000000,
			MaxOutput:  65536,
			Efforts:    fourTier,
			ToolChoice: true,
		},
		{
			ID:         "qwen3.7-plus",
			Context:    1000000,
			MaxOutput:  64000,
			Efforts:    fourTier,
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "qwen3.6-flash",
			Context:    1000000,
			MaxOutput:  65536,
			Efforts:    fourTier,
			ToolChoice: true,
			Images:     true,
		},
	}
}
