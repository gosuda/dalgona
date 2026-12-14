package compat

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
)

const (
	DefaultMiniMaxBaseURL = "https://api.minimax.io/anthropic"
	miniMaxBaseURLEnv     = "MINIMAX_BASE_URL"
	miniMaxCodeKeyEnv     = "MINIMAX_CODE_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
	miniMaxAPIKeyEnv      = "MINIMAX_API_KEY"      //nolint:gosec // G101: environment variable name, not a credential value
	miniMaxM4MaxOutput    = 262144
	miniMaxM3MaxOutput    = 128000
)

func NewMiniMax(cfg ProviderConfig) *Router {
	const id = "minimax"

	rawBase := resolveBaseURL(cfg.BaseURL, miniMaxBaseURLEnv, DefaultMiniMaxBaseURL)
	anthropicBase := EnsureV1Suffix(rawBase)
	chatBase := deriveMiniMaxChatBaseURL(rawBase)
	keyFn := resolveKeyFunc(cfg.APIKey, miniMaxCodeKeyEnv, miniMaxAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)

	anthropicClient := WrapClient(cfg.Client, &Transport{
		TransformBody: transformMiniMaxAnthropicBody,
	})
	chatClient := WrapClient(cfg.Client, &Transport{
		TransformBody: transformMiniMaxChatBody,
	})

	return NewRouter(RouterConfig{
		ProviderID:     id,
		DefaultWire:    WireAnthropic,
		Route:          routeMiniMax,
		ListWire:       WireAnthropic,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		PrepareRequest: prepareMiniMaxRequest,
		WrapStream: func(wire Wire, _ model.Request, stream model.Stream) model.Stream {
			if wire == WireChatCompat {
				return NewStreamFilter(stream, CumulativeReasoningDedupFilter())
			}
			return stream
		},
		Anthropic: anthropic.New(anthropic.Config{
			ProviderID:     id,
			BaseURL:        anthropicBase,
			APIKey:         keyFn,
			Client:         anthropicClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		ChatCompat: chatcompat.New(chatcompat.Config{
			ProviderID:     id,
			BaseURL:        chatBase,
			APIKey:         keyFn,
			APIKeyEnv:      miniMaxAPIKeyEnv,
			Client:         chatClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		Catalog: Catalog{
			Seeded:         miniMaxSeededModels(),
			Enrich:         enrichMiniMaxModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func deriveMiniMaxChatBaseURL(anthropicBase string) string {
	trimmed := TrimV1Suffix(anthropicBase)
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, "/anthropic") {
		return trimmed[:len(trimmed)-len("/anthropic")] + "/v1"
	}
	return EnsureV1Suffix(trimmed)
}

func routeMiniMax(modelID string) Wire {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if strings.HasSuffix(lower, "-lightning") {
		return WireChatCompat
	}
	return WireAnthropic
}

func miniMaxMandatoryThinking(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return hasAnyPrefixLower(lower, "minimax-m4", "minimax-m3.1", "minimax-m2")
}

func miniMaxStripsSampling(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(lower, "minimax-m4") || lower == "minimax-m3.1-flash"
}

func prepareMiniMaxRequest(ctx context.Context, _ Wire, req model.Request) (context.Context, model.Request, error) {
	req.Reasoning = resolveMiniMaxEffort(req.Model, req.Reasoning)
	return ctx, req, nil
}

func resolveMiniMaxEffort(modelID, requested string) string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if isReasoningDisabled(requested) {
		return miniMaxDisabledFallback(lower, isExplicitlyDisabled(requested))
	}
	ladder := miniMaxEffortLadder(lower)
	return clampEffortToLadder(requested, ladder)
}

func miniMaxDisabledFallback(lowerModel string, explicitOff bool) string {
	if !miniMaxMandatoryThinking(lowerModel) {
		return ""
	}
	if explicitOff {
		return "low"
	}
	if strings.HasPrefix(lowerModel, "minimax-m4") || strings.HasPrefix(lowerModel, "minimax-m3.1") {
		return "max"
	}
	return "low"
}

func miniMaxEffortLadder(lowerModel string) []string {
	if strings.HasPrefix(lowerModel, "minimax-m4") || strings.HasPrefix(lowerModel, "minimax-m3.1") {
		return []string{"low", "medium", "high", "xhigh", "max"}
	}
	return []string{"low", "medium", "high"}
}

func transformMiniMaxAnthropicBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(strings.TrimSpace(meta.Request.Model))
	if err := clampMiniMaxM4MaxTokens(obj, lower); err != nil {
		return nil, err
	}
	if miniMaxMandatoryThinking(lower) {
		if err := ensureMiniMaxThinkingEnabled(obj); err != nil {
			return nil, err
		}
	}
	if miniMaxStripsSampling(lower) {
		obj.Delete("temperature", "top_p", "top_k")
	}
	obj.Delete("context_management")
	return MarshalJSONObject(obj)
}

func clampMiniMaxM4MaxTokens(obj JSONObject, lowerModel string) error {
	if !strings.HasPrefix(lowerModel, "minimax-m4") {
		return nil
	}
	val, ok := obj.Int("max_tokens")
	if ok && val > 0 && val <= miniMaxM4MaxOutput {
		return nil
	}
	return obj.Set("max_tokens", miniMaxM4MaxOutput)
}

func ensureMiniMaxThinkingEnabled(obj JSONObject) error {
	raw, ok := obj["thinking"]
	if !ok || len(raw) == 0 {
		return obj.Set("thinking", struct {
			Type string `json:"type"`
		}{Type: "adaptive"})
	}
	thinkingObj, err := ParseJSONObject(raw)
	if err != nil {
		return nil
	}
	kind, _ := thinkingObj.String("type")
	if kind == "" || kind == "disabled" {
		return obj.Set("thinking", struct {
			Type string `json:"type"`
		}{Type: "adaptive"})
	}
	return nil
}

func transformMiniMaxChatBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	obj.Delete("store")
	if miniMaxMandatoryThinking(meta.Request.Model) {
		effort := resolveMiniMaxEffort(meta.Request.Model, meta.Request.Reasoning)
		if err := obj.Set("reasoning_effort", effort); err != nil {
			return nil, err
		}
	}
	return MarshalJSONObject(obj)
}

func miniMaxSeededModels() []model.Model {
	return []model.Model{
		{
			ID:         "MiniMax-M4",
			Context:    1000000,
			MaxOutput:  miniMaxM4MaxOutput,
			Efforts:    []string{"low", "medium", "high", "xhigh", "max"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "MiniMax-M3.1-Flash",
			Context:    1000000,
			MaxOutput:  miniMaxM3MaxOutput,
			Efforts:    []string{"low", "medium", "high", "xhigh", "max"},
			ToolChoice: true,
		},
		{
			ID:         "MiniMax-M3",
			Context:    1000000,
			MaxOutput:  miniMaxM3MaxOutput,
			Efforts:    []string{"low", "medium", "high"},
			ToolChoice: true,
		},
		{
			ID:         "MiniMax-M2.7",
			Context:    204800,
			MaxOutput:  miniMaxM3MaxOutput,
			Efforts:    []string{"low", "medium", "high"},
			ToolChoice: true,
		},
	}
}

func enrichMiniMaxModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if strings.HasPrefix(lower, "minimax-m4") {
		if item.MaxOutput == 0 || item.MaxOutput > miniMaxM4MaxOutput {
			item.MaxOutput = miniMaxM4MaxOutput
		}
		item.Images = true
	}
	if len(item.Efforts) == 0 {
		item.Efforts = slices.Clone(miniMaxEffortLadder(lower))
	}
	return item
}
