package compat

import (
	"context"
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/model/google"
)

const (
	DefaultOpenCodeGoBaseURL = "https://opencode.ai/inference/go"
	openCodeBaseURLEnv       = "OPENCODE_BASE_URL"
	openCodeAPIKeyEnv        = "OPENCODE_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
)

func NewOpenCodeGo(cfg ProviderConfig) *Router {
	const id = "opencode-go"
	basePath := TrimV1Suffix(resolveBaseURL(cfg.BaseURL, openCodeBaseURLEnv, DefaultOpenCodeGoBaseURL))
	v1Base := EnsureV1Suffix(basePath)
	keyFn := resolveKeyFunc(cfg.APIKey, openCodeAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)

	chatClient := WrapClient(cfg.Client, &Transport{
		Before: openCodeBeforeCommon,
	})
	responsesClient := WrapClient(cfg.Client, &Transport{
		Before: openCodeBeforeCommon,
	})
	anthropicClient := WrapClient(cfg.Client, &Transport{
		Before: func(req *http.Request, meta RequestMeta) error {
			return openCodeBeforeAnthropic(req, meta, keyFn)
		},
	})
	googleClient := WrapClient(cfg.Client, &Transport{
		Before: openCodeBeforeGoogle,
	})

	return NewRouter(RouterConfig{
		ProviderID:     id,
		DefaultWire:    WireChatCompat,
		Route:          routeOpenCodeGo,
		ListWire:       WireChatCompat,
		FallbackOnList: true,
		SessionID:      cfg.SessionID,
		SendsImages:    true,
		ChatCompat: chatcompat.New(chatcompat.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			APIKeyEnv:      openCodeAPIKeyEnv,
			Client:         chatClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		OpenAI: openai.New(openai.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			Client:         responsesClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
			OmitToolChoice: true,
		}),
		Anthropic: anthropic.New(anthropic.Config{
			ProviderID:     id,
			BaseURL:        v1Base,
			APIKey:         keyFn,
			Client:         anthropicClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		Google: google.New(google.Config{
			ProviderID:     id,
			BaseURL:        basePath,
			APIKey:         keyFn,
			Client:         googleClient,
			Retry:          retry,
			ContextWindows: cfg.ContextWindows,
		}),
		Catalog: Catalog{
			Seeded:         openCodeGoSeededModels(),
			Enrich:         enrichOpenCodeGoModel,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func openCodeBeforeCommon(req *http.Request, meta RequestMeta) error {
	if meta.SessionID != "" {
		req.Header.Set("x-opencode-session", meta.SessionID)
	}
	return nil
}

func openCodeBeforeAnthropic(req *http.Request, meta RequestMeta, keyFn func(context.Context) (string, error)) error {
	if meta.SessionID != "" {
		req.Header.Set("x-opencode-session", meta.SessionID)
		req.Header.Set("X-Claude-Code-Session-Id", meta.SessionID)
	}
	req.Header.Del("Authorization")
	req.Header.Del("anthropic-beta")
	if req.Header.Get("X-Api-Key") == "" && keyFn != nil {
		key, err := keyFn(req.Context())
		if err != nil {
			return err
		}
		if key != "" {
			req.Header.Set("X-Api-Key", key)
		}
	}
	return nil
}

func openCodeBeforeGoogle(req *http.Request, meta RequestMeta) error {
	if meta.SessionID != "" {
		req.Header.Set("x-opencode-session", meta.SessionID)
	}
	req.URL.Path = strings.Replace(req.URL.Path, "/v1beta/models/", "/v1/models/", 1)
	return nil
}

func routeOpenCodeGo(modelID string) Wire {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if wire := openCodeGoPinnedWire(id); wire != 0 {
		return wire
	}
	if base := stripOpenCodeVariant(id); base != "" {
		if wire := openCodeGoPinnedWire(base); wire != 0 {
			return wire
		}
	}
	return WireChatCompat
}

func openCodeGoPinnedWire(id string) Wire {
	switch {
	case id == "gemini-4-argon" || id == "gemini-4-argon-contributor" || strings.HasPrefix(id, "gemini-"):
		return WireGoogle
	case id == "union-alpha" || strings.HasPrefix(id, "claude-"):
		return WireAnthropic
	case isOpenCodeGoResponsesModel(id):
		return WireOpenAI
	default:
		return 0
	}
}

func isOpenCodeGoResponsesModel(id string) bool {
	if hasAnyPrefixLower(id, "muse-spark-", "muse-ember-") {
		return true
	}
	switch id {
	case "deepseek-v4-flash", "subq-savant-1.4-free", "gpt-5.6-luna", "gpt-6-luna", "grok-4.6":
		return true
	default:
		return false
	}
}

func stripOpenCodeVariant(id string) string {
	for _, suffix := range []string{"-contributor", "-free"} {
		if strings.HasSuffix(id, suffix) && len(id) > len(suffix) {
			return id[:len(id)-len(suffix)]
		}
	}
	return ""
}

func openCodeGoSeededModels() []model.Model {
	return []model.Model{
		{
			ID:         "kimi-k2.7-code",
			Context:    262144,
			MaxOutput:  131072,
			Efforts:    []string{"minimal", "low", "medium", "high"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "deepseek-v4-pro",
			Context:    1000000,
			MaxOutput:  384000,
			Efforts:    []string{"low", "high", "max"},
			ToolChoice: false,
		},
		{
			ID:         "deepseek-flash",
			Context:    1000000,
			MaxOutput:  384000,
			Efforts:    []string{"low", "high", "max"},
			ToolChoice: false,
			Images:     true,
		},
		{
			ID:         "gemini-4-argon",
			Context:    1048576,
			MaxOutput:  65536,
			Efforts:    []string{"low", "medium", "high"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "claude-haiku-5-5",
			Context:    200000,
			MaxOutput:  64000,
			Efforts:    []string{"low", "medium", "high"},
			ToolChoice: true,
			Images:     true,
		},
		{
			ID:         "muse-spark-1.3-contributor",
			Context:    1048576,
			MaxOutput:  131072,
			Efforts:    []string{"minimal", "low", "medium", "high", "xhigh"},
			ToolChoice: false,
			Images:     true,
		},
		{
			ID:         "minimax-m3",
			Context:    1000000,
			MaxOutput:  128000,
			Efforts:    []string{"minimal", "low", "medium", "high", "xhigh"},
			ToolChoice: true,
		},
	}
}

func enrichOpenCodeGoModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if lower == "deepseek-flash" || lower == "deepseek-v4.1-flash" {
		item.Images = true
		item.ToolChoice = false
	}
	if lower == "gemini-4-argon" || lower == "gemini-4-argon-contributor" {
		item.Images = true
		if len(item.Efforts) == 0 {
			item.Efforts = []string{"low", "medium", "high"}
		}
	}
	return item
}
