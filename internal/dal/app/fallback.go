package app

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/antigravity"
	"github.com/gosuda/dalgona/internal/dal/model/chatgpt"
	"github.com/gosuda/dalgona/internal/dal/model/copilot"
	"github.com/gosuda/dalgona/internal/dal/model/cursor"
	"github.com/gosuda/dalgona/internal/dal/model/devin"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	"github.com/gosuda/dalgona/internal/dal/model/google"
	"github.com/gosuda/dalgona/internal/dal/model/zai"
)

type fallbackContextKey struct{}

type fallbackContext struct {
	sessionID string
	role      string
}

func WithFallbackContext(ctx context.Context, sessionID, role string) context.Context {
	return context.WithValue(ctx, fallbackContextKey{}, fallbackContext{sessionID: sessionID, role: role})
}

func fallbackContextOf(ctx context.Context) fallbackContext {
	v, _ := ctx.Value(fallbackContextKey{}).(fallbackContext)
	return v
}

type fallbackProvider struct {
	model.Provider
	id       string
	cfg      config.Config
	creds    *credentials
	retry    model.RetryOptions
	windows  map[string]map[string]int
	cacheDir string
	onNotice func(string)
}

type fallbackImageProvider struct {
	*fallbackProvider
	sender model.ImageSender
}

func (p fallbackImageProvider) SendsImages() bool { return p.sender.SendsImages() }

func wrapFallbackProvider(base model.Provider, id string, cfg config.Config, creds *credentials, retry model.RetryOptions) model.Provider {
	if !shouldWrapFallback(id, cfg, creds) {
		return base
	}
	fp := &fallbackProvider{
		Provider: base,
		id:       id,
		cfg:      cfg,
		creds:    creds,
		retry:    retry,
		windows:  contextWindows(cfg.Models),
		cacheDir: filepath.Join(cfg.Home, "cache"),
		onNotice: creds.onNotice,
	}
	if sender, ok := base.(model.ImageSender); ok {
		return fallbackImageProvider{fallbackProvider: fp, sender: sender}
	}
	return fp
}

func shouldWrapFallback(id string, cfg config.Config, creds *credentials) bool {
	if cfg.Preset != "" || cfg.UsageReservePct > 0 {
		return true
	}
	if creds == nil || creds.store == nil {
		return false
	}
	slots, err := creds.store.StoredSlots(context.Background(), id)
	return err == nil && len(slots) > 1
}

func (p *fallbackProvider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	plan := p.buildPlan(ctx, req.Model)
	if !p.needsRouter(ctx, plan) {
		return p.Provider.Stream(ctx, req)
	}
	router := p.creds.ensureRouter(p.cfg)
	out := model.NewEventStream(ctx, 32)
	go p.executeStream(ctx, router, plan, req, out)
	return out, nil
}

func (p *fallbackProvider) executeStream(ctx context.Context, router *fallback.Router, plan fallback.Plan, req model.Request, out *model.EventStream) {
	emittedError := false
	emit := func(ev model.Event) {
		if _, isErr := ev.(model.Error); isErr {
			emittedError = true
		}
		out.Emit(ev)
	}
	_, err := router.Execute(ctx, plan, req, fallback.Callbacks{
		Open:     p.openLeaseStream,
		Emit:     emit,
		OnNotice: p.onNotice,
	})
	if err != nil && !emittedError {
		out.Emit(model.Error{Err: err, Message: err.Error()})
	}
	out.Finish(nil)
}

func (p *fallbackProvider) needsRouter(ctx context.Context, plan fallback.Plan) bool {
	if len(plan.SameModelAlternates) > 0 || len(plan.FallbackChain) > 0 {
		return true
	}
	slots, err := p.creds.store.StoredSlots(ctx, p.id)
	if err == nil && len(slots) > 1 {
		return true
	}
	return plan.Role != "" && plan.Role != "lead" && plan.Role != "default" && p.cfg.UsageReservePct > 0
}

func (p *fallbackProvider) buildPlan(ctx context.Context, modelName string) fallback.Plan {
	fctx := fallbackContextOf(ctx)
	reserve := p.cfg.UsageReservePct
	primary := p.candidateFor(p.id, modelName)
	role := cmp.Or(fctx.role, "default")
	return fallback.Plan{
		SessionID:     cmp.Or(fctx.sessionID, p.id),
		Role:          role,
		ReservePct:    &reserve,
		Primary:       primary,
		FallbackChain: p.presetFallbackCandidates(primary, role),
		RevertPolicy:  fallback.RevertCooldownExpiry,
	}
}

func (p *fallbackProvider) presetFallbackCandidates(primary fallback.Candidate, role string) []fallback.Candidate {
	if p.cfg.Preset == "" {
		return nil
	}
	preset, ok := p.cfg.LookupPreset(p.cfg.Preset, authenticatedProvidersOf(p.creds.store)...)
	if !ok {
		return nil
	}
	rawList := roleFallbacksFor(preset, role)
	var out []fallback.Candidate
	for _, selector := range rawList {
		prov, mod, err := model.ParseModelID(selector)
		if err != nil || (prov == primary.Provider && mod == primary.Model) {
			continue
		}
		out = append(out, p.candidateFor(prov, mod))
	}
	return out
}

func roleFallbacksFor(preset config.PresetSpec, role string) []string {
	roleKey := cmp.Or(role, "default")
	if roleSpec, ok := preset.Roles[roleKey]; ok {
		if len(roleSpec.Fallbacks) > 0 || roleKey != "default" {
			return roleSpec.Fallbacks
		}
		return preset.Fallbacks
	}
	if roleSpec, ok := preset.Roles["default"]; ok && len(roleSpec.Fallbacks) > 0 {
		return roleSpec.Fallbacks
	}
	return preset.Fallbacks
}

func (p *fallbackProvider) candidateFor(providerID, modelName string) fallback.Candidate {
	spec := p.cfg.Providers[providerID]
	wire := cmp.Or(spec.Wire, defaultWireFor(providerID))
	var efforts []string
	if modelSpec, ok := p.cfg.Models[providerID+"/"+modelName]; ok && len(modelSpec.Efforts) > 0 {
		efforts = slices.Clone(modelSpec.Efforts)
	} else if caps, ok := model.Capabilities(providerID, modelName); ok {
		efforts = caps.Efforts
	}
	return fallback.Candidate{
		Provider:  providerID,
		Model:     modelName,
		Wire:      wire,
		APIKeyEnv: spec.APIKeyEnv,
		Efforts:   efforts,
	}
}

func defaultWireFor(providerID string) string {
	switch providerID {
	case "anthropic":
		return config.WireAnthropicMessages
	case "openai", "chatgpt", "muse-code", "xai":
		return config.WireOpenAIResponses
	default:
		return config.WireChatCompletions
	}
}

func (p *fallbackProvider) openLeaseStream(ctx context.Context, target fallback.Candidate, lease pool.Lease, req model.Request) (model.Stream, error) {
	provider := p.buildLeasedProvider(target.Provider, lease)
	singleAttemptCtx := model.WithRetryWatch(ctx, model.RetryWatch{
		ReplaySafe: func() bool { return false },
	})
	return provider.Stream(singleAttemptCtx, req)
}

type leasedProviderSpec struct {
	lease    pool.Lease
	tokenFn  func(context.Context) (string, error)
	retry    model.RetryOptions
	windows  map[string]int
	cacheDir string
}

type leasedProviderBuilder func(leasedProviderSpec) model.Provider

var builtinLeasedBuilders = map[string]leasedProviderBuilder{
	"openai": func(s leasedProviderSpec) model.Provider {
		return openai.New(openai.Config{APIKey: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"anthropic": func(s leasedProviderSpec) model.Provider {
		if s.lease.Credential.Type == "oauth" && s.lease.Credential.Access != "" {
			return anthropic.New(anthropic.Config{Token: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
		}
		return anthropic.New(anthropic.Config{APIKey: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"google": func(s leasedProviderSpec) model.Provider {
		return google.New(google.Config{APIKey: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"muse-code": func(s leasedProviderSpec) model.Provider {
		return openai.New(openai.Config{BaseURL: "https://api.meta.ai/v1", APIKey: s.tokenFn, DisableCustomTools: true, OmitToolChoice: true, Retry: s.retry, ContextWindows: s.windows})
	},
	"xai": func(s leasedProviderSpec) model.Provider {
		return openai.New(openai.Config{BaseURL: "https://api.x.ai/v1", APIKey: s.tokenFn, OmitReasoningSummary: true, Retry: s.retry, ContextWindows: s.windows})
	},
	"zai": func(s leasedProviderSpec) model.Provider {
		return zai.New(zai.Config{APIKey: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"copilot": func(s leasedProviderSpec) model.Provider {
		return copilot.New(copilot.Config{Token: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"antigravity": func(s leasedProviderSpec) model.Provider {
		return antigravity.New(antigravity.Config{Token: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"cursor": func(s leasedProviderSpec) model.Provider {
		return cursor.New(cursor.Config{Token: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"devin": func(s leasedProviderSpec) model.Provider {
		return devin.New(devin.Config{APIKey: s.tokenFn, Retry: s.retry, ContextWindows: s.windows})
	},
	"chatgpt": func(s leasedProviderSpec) model.Provider {
		tok := oauth.Token{Access: s.lease.Bearer, Account: cmp.Or(s.lease.Credential.AccountID, s.lease.Credential.Account)}
		return chatgpt.New(chatgpt.Config{
			Token:          func(context.Context) (oauth.Token, error) { return tok, nil },
			Retry:          s.retry,
			ContextWindows: s.windows,
			CacheDir:       s.cacheDir,
		})
	},
}

func (p *fallbackProvider) buildLeasedProvider(providerID string, lease pool.Lease) model.Provider {
	tokenFn := func(context.Context) (string, error) { return lease.Bearer, nil }
	windows := p.windows[providerID]
	if spec, ok := p.cfg.Providers[providerID]; ok {
		return buildDeclarativeProvider(spec, tokenFn, p.retry, windows)
	}
	if builder, ok := builtinLeasedBuilders[providerID]; ok {
		return builder(leasedProviderSpec{
			lease:    lease,
			tokenFn:  tokenFn,
			retry:    p.retry,
			windows:  windows,
			cacheDir: p.cacheDir,
		})
	}
	return openai.New(openai.Config{APIKey: tokenFn, Retry: p.retry, ContextWindows: windows})
}
