package compat

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
	"github.com/gosuda/dalgona/dal/model/openai"
)

const (
	DefaultOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	openRouterBaseURLEnv     = "OPENROUTER_BASE_URL"
	openRouterAPIKeyEnv      = "OPENROUTER_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
)

type routerSearch struct {
	*chatcompat.Provider
	responses *openai.Provider
}

func (p routerSearch) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	return p.responses.SearchResponses(ctx, id, query, openai.SearchTool{Type: "openrouter:web_search"})
}

func NewOpenRouter(cfg ProviderConfig) *Router {
	const id = "openrouter"
	baseURL := resolveBaseURL(cfg.BaseURL, openRouterBaseURLEnv, DefaultOpenRouterBaseURL)
	keyFn := resolveKeyFunc(cfg.APIKey, openRouterAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)
	client := WrapClient(cfg.Client, &Transport{
		TransformBody: transformOpenRouterBody,
	})
	backend := chatcompat.New(chatcompat.Config{
		ProviderID:     id,
		BaseURL:        baseURL,
		APIKey:         keyFn,
		APIKeyEnv:      openRouterAPIKeyEnv,
		Client:         client,
		Retry:          retry,
		ContextWindows: cfg.ContextWindows,
	})
	return NewRouter(RouterConfig{
		ProviderID:  id,
		DefaultWire: WireChatCompat,
		ChatCompat: routerSearch{
			Provider: backend,
			responses: openai.New(openai.Config{
				ProviderID:     id,
				BaseURL:        baseURL,
				Client:         cfg.Client,
				APIKey:         keyFn,
				OmitToolChoice: true,
			}),
		},
		ListWire:       WireChatCompat,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		PrepareRequest: prepareOpenRouterRequest,
		Catalog: Catalog{
			Seeded:         openRouterSeededModels(),
			Filter:         isOpenRouterChatModel,
			FallbackOnly:   true,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func prepareOpenRouterRequest(ctx context.Context, _ Wire, req model.Request) (context.Context, model.Request, error) {
	if !isGeminiModelID(req.Model) {
		return ctx, req, nil
	}
	req.Messages = wrapGeminiToolResults(req.Messages)
	return ctx, req, nil
}

func transformOpenRouterBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	obj.Delete("reasoning_effort")
	if !isReasoningDisabled(meta.Request.Reasoning) {
		effort := strings.ToLower(strings.TrimSpace(meta.Request.Reasoning))
		if err := obj.Set("reasoning", struct {
			Effort string `json:"effort"`
		}{Effort: effort}); err != nil {
			return nil, err
		}
	}
	return MarshalJSONObject(obj)
}

func isGeminiModelID(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(lower, "google/gemini") || strings.HasPrefix(lower, "gemini-") || strings.Contains(lower, "/gemini-")
}

func wrapGeminiToolResults(messages []model.Message) []model.Message {
	cloned := slices.Clone(messages)
	for i := range cloned {
		if len(cloned[i].ToolResults) == 0 {
			continue
		}
		results := slices.Clone(cloned[i].ToolResults)
		for j := range results {
			results[j].Output = wrapToolResultJSON(results[j])
		}
		cloned[i].ToolResults = results
	}
	return cloned
}

func wrapToolResultJSON(result model.ToolResult) jsontext.Value {
	text := model.ToolResultText(result.Output)
	if result.IsError {
		encoded, err := json.Marshal(struct {
			Error string `json:"error"`
		}{Error: text})
		if err == nil {
			return jsontext.Value(encoded)
		}
		return result.Output
	}
	encoded, err := json.Marshal(struct {
		Output string `json:"output"`
	}{Output: text})
	if err == nil {
		return jsontext.Value(encoded)
	}
	return result.Output
}

func isOpenRouterChatModel(item model.Model) bool {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if lower == "" {
		return false
	}
	return !containsAnyLower(lower,
		"embed", "whisper", "transcribe", "rerank", "moderation",
		"tts", "stt", "veo-", "hailuo-", "wan-2", "dall-e", "sora",
		"gemini-3-pro-image", "gpt-image-", "audio-only",
	)
}

func openRouterSeededModels() []model.Model {
	return []model.Model{
		{
			ID:         "openai/gpt-5.5",
			Context:    400000,
			MaxOutput:  128000,
			Efforts:    []string{"low", "medium", "high", "xhigh"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "anthropic/claude-sonnet-5",
			Context:    1000000,
			MaxOutput:  64000,
			Efforts:    []string{"low", "medium", "high", "xhigh", "max"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "google/gemini-3.5-flash",
			Context:    1048576,
			MaxOutput:  65536,
			Efforts:    []string{"minimal", "low", "medium", "high"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "deepseek/deepseek-v4-pro",
			Context:    1000000,
			MaxOutput:  384000,
			Efforts:    []string{"high"},
			ToolChoice: false,
		},
	}
}
