package compat

import (
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
)

const (
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	openAIBaseURLEnv     = "OPENAI_BASE_URL"
)

func NewOpenAI(cfg ProviderConfig) *Router {
	baseURL := resolveBaseURL(cfg.BaseURL, openAIBaseURLEnv, DefaultOpenAIBaseURL)
	retry := normalizeRetry(cfg.Retry, 0)
	backend := openai.New(openai.Config{
		BaseURL:        baseURL,
		APIKey:         cfg.APIKey,
		Client:         cfg.Client,
		Retry:          retry,
		ContextWindows: cfg.ContextWindows,
	})
	return NewRouter(RouterConfig{
		ProviderID:  "openai",
		DefaultWire: WireOpenAI,
		OpenAI:      backend,
		ListWire:    WireOpenAI,
		SessionID:   cfg.SessionID,
		SendsImages: true,
		Catalog: Catalog{
			Filter:         IsOpenAIChatModel,
			Enrich:         enrichOpenAIModel,
			FallbackOnly:   true,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func IsOpenAIChatModel(item model.Model) bool {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if lower == "" {
		return false
	}
	if containsAnyLower(lower,
		"embed", "whisper", "tts", "dall-e", "moderation", "realtime", "sora",
		"transcribe", "gpt-image-", "omni-speech", "babbage", "davinci",
		"-audio-", "-decisions",
	) {
		return false
	}
	return true
}

func OpenAIEffortLadder(modelID string) []string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case hasAnyPrefixLower(lower, "gpt-5.6", "gpt-6", "daybreak-"):
		return []string{"low", "medium", "high", "xhigh", "max"}
	case hasAnyPrefixLower(lower, "gpt-5.2", "gpt-5.3", "gpt-5.4", "gpt-5.5"):
		return []string{"low", "medium", "high", "xhigh"}
	case strings.HasPrefix(lower, "gpt-5.1-codex-mini"):
		return []string{"medium", "high"}
	case strings.HasPrefix(lower, "gpt-5"):
		return []string{"minimal", "low", "medium", "high"}
	case strings.HasPrefix(lower, "codex-mini"):
		return []string{"minimal", "low", "medium", "high", "xhigh"}
	case hasAnyPrefixLower(lower, "o1", "o3", "o4"):
		return []string{"low", "medium", "high"}
	default:
		return nil
	}
}

func enrichOpenAIModel(item model.Model) model.Model {
	if len(item.Efforts) == 0 {
		if ladder := OpenAIEffortLadder(item.ID); len(ladder) > 0 {
			item.Efforts = slices.Clone(ladder)
		}
	}
	return item
}
