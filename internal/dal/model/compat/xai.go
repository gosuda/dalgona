package compat

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	DefaultXAIBaseURL = "https://api.x.ai/v1"
	xaiBaseURLEnv     = "XAI_BASE_URL"
	xaiAPIKeyEnv      = "XAI_API_KEY" //nolint:gosec // G101: environment variable name, not a credential value
)

func NewXAI(cfg ProviderConfig) *Router {
	const id = "xai"
	baseURL := resolveBaseURL(cfg.BaseURL, xaiBaseURLEnv, DefaultXAIBaseURL)
	keyFn := resolveKeyFunc(cfg.APIKey, xaiAPIKeyEnv)
	retry := normalizeRetry(cfg.Retry, 0)
	client := WrapClient(cfg.Client, &Transport{
		Before:        xaiBefore,
		TransformBody: transformXAIBody,
	})
	backend := openai.New(openai.Config{
		ProviderID:           id,
		BaseURL:              baseURL,
		APIKey:               keyFn,
		Client:               client,
		Retry:                retry,
		ContextWindows:       cfg.ContextWindows,
		DisableCustomTools:   true,
		OmitReasoningSummary: true,
	})
	return NewRouter(RouterConfig{
		ProviderID:  id,
		DefaultWire: WireOpenAI,
		OpenAI:      backend,
		ListWire:    WireOpenAI,
		SessionID:   cfg.SessionID,
		SendsImages: true,
		PrepareRequest: func(ctx context.Context, wire Wire, req model.Request) (context.Context, model.Request, error) {
			if err := preflightXAIHostPin(ctx, baseURL, keyFn); err != nil {
				return ctx, req, err
			}
			return prepareXAIRequest(ctx, wire, req)
		},
		PreFlightModels: func(ctx context.Context) error {
			return preflightXAIHostPin(ctx, baseURL, keyFn)
		},
		Catalog: Catalog{
			Filter:         IsXAIChatModel,
			Enrich:         enrichXAIModel,
			FallbackOnly:   true,
			ContextWindows: cfg.ContextWindows,
		},
	})
}

func preflightXAIHostPin(ctx context.Context, baseURL string, keyFn func(context.Context) (string, error)) error {
	if keyFn == nil {
		return nil
	}
	key, err := keyFn(ctx)
	if err != nil {
		return err
	}
	if !IsXAIJWT(StripBearerPrefix(key)) {
		return nil
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return fmt.Errorf("xai: invalid base URL %s: %w", baseURL, err)
	}
	return ValidateXAIJWTHost(parsed)
}

func xaiBefore(req *http.Request, meta RequestMeta) error {
	bearer := StripBearerPrefix(req.Header.Get("Authorization"))
	if IsXAIJWT(bearer) {
		if err := ValidateXAIJWTHost(req.URL); err != nil {
			return err
		}
	}
	if meta.SessionID != "" && req.Header.Get("x-grok-conv-id") == "" {
		req.Header.Set("x-grok-conv-id", meta.SessionID)
	}
	return nil
}

func IsXAIJWT(token string) bool {
	trimmed := strings.TrimSpace(token)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return false
	}
	if parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	header, err1 := decodeJWTPart(parts[0])
	payload, err2 := decodeJWTPart(parts[1])
	return err1 == nil && err2 == nil && strings.HasPrefix(header, "{") && strings.HasPrefix(payload, "{")
}

func decodeJWTPart(part string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(part, "="))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func ValidateXAIJWTHost(target *url.URL) error {
	if target == nil {
		return fmt.Errorf("xai: OAuth JWT requires an https://*.x.ai base URL")
	}
	if _, err := oauth.ValidateXAIEndpoint(target.String(), "base_url"); err != nil {
		return fmt.Errorf("xai: OAuth JWT host pin rejected %s: %w", target.String(), err)
	}
	host := strings.ToLower(target.Hostname())
	if !strings.HasSuffix(host, ".x.ai") || len(host) <= len(".x.ai") {
		return fmt.Errorf("xai: OAuth JWT host pin requires https://*.x.ai, got %s", target.String())
	}
	return nil
}

func IsXAIDialLessModel(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if containsAnyLower(lower, "grok-build", "grok-code-fast", "composer") || strings.HasSuffix(lower, "reasoning") {
		return true
	}
	return !xaiSupportsEffortDial(lower)
}

func xaiSupportsEffortDial(lower string) bool {
	return containsAnyLower(lower,
		"grok-3-mini", "grok-4.3", "grok-4-3", "grok-4.5", "grok-4-5",
		"grok-4.6", "grok-4-6", "grok-4.7", "grok-4-7",
		"grok-4.20-multi-agent", "grok-latest",
	)
}

func xaiSupportsXHigh(lower string) bool {
	return containsAnyLower(lower, "grok-4.6", "grok-4-6", "grok-4.7", "grok-4-7", "grok-4.20-multi-agent")
}

func prepareXAIRequest(ctx context.Context, _ Wire, req model.Request) (context.Context, model.Request, error) {
	if IsXAIDialLessModel(req.Model) || isReasoningDisabled(req.Reasoning) {
		req.Reasoning = ""
		return ctx, req, nil
	}
	req.Reasoning = mapXAIEffort(req.Model, req.Reasoning)
	return ctx, req, nil
}

func mapXAIEffort(modelID, requested string) string {
	lowerModel := strings.ToLower(strings.TrimSpace(modelID))
	switch strings.ToLower(strings.TrimSpace(requested)) {
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	case "xhigh", "max":
		if xaiSupportsXHigh(lowerModel) {
			return "xhigh"
		}
		return "high"
	default:
		return "high"
	}
}

func transformXAIBody(raw []byte, _ *http.Request, meta RequestMeta) ([]byte, error) {
	obj, err := ParseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	if IsXAIDialLessModel(meta.Request.Model) {
		obj.Delete("reasoning", "include")
	}
	return MarshalJSONObject(obj)
}

func IsXAIChatModel(item model.Model) bool {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if lower == "" {
		return false
	}
	return !containsAnyLower(lower,
		"imagine-image", "imagine-video", "grok-tts", "grok-stt", "grok-voice",
		"embed", "whisper", "moderation", "-tts", "-stt", "-video", "-image",
	)
}

func enrichXAIModel(item model.Model) model.Model {
	lower := strings.ToLower(strings.TrimSpace(item.ID))
	if IsXAIDialLessModel(lower) {
		item.Efforts = nil
		return item
	}
	if xaiSupportsXHigh(lower) {
		item.Efforts = slices.Clone([]string{"minimal", "low", "medium", "high", "xhigh"})
		return item
	}
	item.Efforts = slices.Clone([]string{"minimal", "low", "medium", "high"})
	return item
}
