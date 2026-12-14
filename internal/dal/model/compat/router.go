package compat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	model "github.com/gosuda/dalgona/llm"
)

type Wire uint8

const (
	WireChatCompat Wire = iota + 1
	WireOpenAI
	WireAnthropic
	WireGoogle
)

func (w Wire) String() string {
	switch w {
	case WireChatCompat:
		return "chatcompat"
	case WireOpenAI:
		return "openai"
	case WireAnthropic:
		return "anthropic"
	case WireGoogle:
		return "google"
	}
	return "unknown"
}

type ProviderConfig struct {
	BaseURL        string
	APIKey         func(context.Context) (string, error)
	Client         *http.Client
	Retry          model.RetryOptions
	ContextWindows map[string]int
	SessionID      string
}

type RouterConfig struct {
	ProviderID      string
	DefaultWire     Wire
	Route           func(modelID string) Wire
	ChatCompat      model.Provider
	OpenAI          model.Provider
	Anthropic       model.Provider
	Google          model.Provider
	ListWire        Wire
	FallbackOnList  bool
	Catalog         Catalog
	SessionID       string
	SendsImages     bool
	PrepareRequest  func(ctx context.Context, wire Wire, req model.Request) (context.Context, model.Request, error)
	WrapStream      func(wire Wire, req model.Request, stream model.Stream) model.Stream
	PreFlightModels func(ctx context.Context) error
}

type Router struct {
	cfg            RouterConfig
	defaultSession string
}

var (
	_ model.Provider    = (*Router)(nil)
	_ model.ImageSender = (*Router)(nil)
)

func NewRouter(cfg RouterConfig) *Router {
	if cfg.DefaultWire == 0 {
		cfg.DefaultWire = WireChatCompat
	}
	if cfg.ListWire == 0 {
		cfg.ListWire = cfg.DefaultWire
	}
	return &Router{
		cfg:            cfg,
		defaultSession: NewSessionID(),
	}
}

func (r *Router) WireFor(modelID string) Wire {
	if r.cfg.Route != nil {
		if wire := r.cfg.Route(modelID); wire != 0 {
			return wire
		}
	}
	return r.cfg.DefaultWire
}

func (r *Router) SendsImages() bool { return r.cfg.SendsImages }

func (r *Router) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	wire := r.WireFor(id)
	backend, err := r.backendFor(wire)
	if err != nil {
		return nil, err
	}
	search, ok := backend.(model.WebSearcher)
	if !ok {
		return nil, model.ErrNoWebSearch
	}
	req := model.Request{Model: id}
	if r.cfg.PrepareRequest != nil {
		ctx, req, err = r.cfg.PrepareRequest(ctx, wire, req)
		if err != nil {
			return nil, err
		}
	}
	ctx = WithRequestMeta(ctx, RequestMeta{
		Provider:  r.cfg.ProviderID,
		Wire:      wire,
		Request:   req,
		SessionID: resolveSessionID(ctx, r.cfg.SessionID, r.defaultSession),
	})
	return search.WebSearch(ctx, req.Model, query)
}

func (r *Router) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	wire := r.WireFor(req.Model)
	backend, err := r.backendFor(wire)
	if err != nil {
		return nil, err
	}
	sessionID := resolveSessionID(ctx, r.cfg.SessionID, r.defaultSession)
	if r.cfg.PrepareRequest != nil {
		ctx, req, err = r.cfg.PrepareRequest(ctx, wire, req)
		if err != nil {
			return nil, err
		}
	}
	ctx = WithRequestMeta(ctx, RequestMeta{
		Provider:  r.cfg.ProviderID,
		Wire:      wire,
		Request:   req,
		SessionID: sessionID,
	})
	stream, err := backend.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	if r.cfg.WrapStream != nil {
		return r.cfg.WrapStream(wire, req, stream), nil
	}
	return stream, nil
}

func (r *Router) Models(ctx context.Context) ([]model.Model, error) {
	if r.cfg.PreFlightModels != nil {
		if err := r.cfg.PreFlightModels(ctx); err != nil {
			return nil, err
		}
	}
	backend, err := r.backendFor(r.cfg.ListWire)
	if err != nil {
		return r.cfg.Catalog.Fallback(), nil
	}
	sessionID := resolveSessionID(ctx, r.cfg.SessionID, r.defaultSession)
	ctx = WithRequestMeta(ctx, RequestMeta{
		Provider:  r.cfg.ProviderID,
		Wire:      r.cfg.ListWire,
		SessionID: sessionID,
	})
	listed, err := backend.Models(ctx)
	if err != nil {
		if r.cfg.FallbackOnList && ctx.Err() == nil && !isAuthListError(err) && len(r.cfg.Catalog.Seeded) > 0 {
			return r.cfg.Catalog.Fallback(), nil
		}
		return nil, err
	}
	return r.cfg.Catalog.Apply(listed), nil
}

func (r *Router) backendFor(wire Wire) (model.Provider, error) {
	switch wire {
	case WireChatCompat:
		if r.cfg.ChatCompat != nil {
			return r.cfg.ChatCompat, nil
		}
	case WireOpenAI:
		if r.cfg.OpenAI != nil {
			return r.cfg.OpenAI, nil
		}
	case WireAnthropic:
		if r.cfg.Anthropic != nil {
			return r.cfg.Anthropic, nil
		}
	case WireGoogle:
		if r.cfg.Google != nil {
			return r.cfg.Google, nil
		}
	}
	return nil, fmt.Errorf("compat: provider %s has no %s backend", r.cfg.ProviderID, wire.String())
}

func isAuthListError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *model.HTTPError
	if errors.As(err, &httpErr) && (httpErr.Status == http.StatusUnauthorized || httpErr.Status == http.StatusForbidden) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "http 401") ||
		strings.Contains(lower, "http 403") ||
		strings.Contains(lower, "status 401") ||
		strings.Contains(lower, "status 403") ||
		strings.Contains(lower, "is not set")
}

var builtinBuilders = map[string]func(ProviderConfig) *Router{
	"openrouter":  NewOpenRouter,
	"deepseek":    NewDeepSeek,
	"opencode-go": NewOpenCodeGo,
	"commandcode": NewCommandCode,
	"minimax":     NewMiniMax,
	"qwen":        NewQwen,
	"kimi":        NewKimi,
	"moonshot":    NewMoonshot,
	"openai":      NewOpenAI,
	"xai":         NewXAI,
}

func New(providerID string, cfg ProviderConfig) (*Router, bool) {
	builder, ok := builtinBuilders[strings.ToLower(strings.TrimSpace(providerID))]
	if !ok {
		return nil, false
	}
	return builder(cfg), true
}
