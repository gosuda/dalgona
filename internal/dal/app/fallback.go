package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/agent"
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
	onNotice  func(string)
	onServed  func(provider, modelID string)
}

func WithFallbackContext(ctx context.Context, sessionID, role string) context.Context {
	return context.WithValue(ctx, fallbackContextKey{}, fallbackContext{sessionID: sessionID, role: role})
}

func fallbackContextOf(ctx context.Context) fallbackContext {
	af := agent.FallbackContextOf(ctx)
	if v, ok := ctx.Value(fallbackContextKey{}).(fallbackContext); ok {
		if af.OnNotice != nil && v.onNotice == nil {
			v.onNotice = af.OnNotice
		}
		if af.OnServed != nil && v.onServed == nil {
			v.onServed = af.OnServed
		}
		return v
	}
	return fallbackContext{sessionID: af.SessionID, role: af.Role, onNotice: af.OnNotice, onServed: af.OnServed}
}

type fallbackProvider struct {
	model.Provider
	id       string
	cfg      config.Config
	cfgFn    func() config.Config
	creds    *credentials
	retry    model.RetryOptions
	windows  map[string]map[string]int
	cacheDir string
	onNotice func(string)
}

func (p *fallbackProvider) currentConfig() config.Config {
	if p.cfgFn != nil {
		return p.cfgFn()
	}
	return p.cfg
}

type fallbackImageProvider struct {
	*fallbackProvider
	sender model.ImageSender
}

func (p fallbackImageProvider) SendsImages() bool { return p.sender.SendsImages() }

type fallbackWrap struct {
	id    string
	cfg   config.Config
	cfgFn func() config.Config
	creds *credentials
	retry model.RetryOptions
}

type fallbackStream struct {
	router   *fallback.Router
	plan     fallback.Plan
	req      model.Request
	onNotice func(string)
	onServed func(provider, modelID string)
	out      *model.EventStream
}

func wrapFallbackProvider(base model.Provider, spec fallbackWrap) model.Provider {
	if !shouldWrapFallback(spec.id, spec.cfg, spec.creds, spec.cfgFn != nil && spec.id != "cursor") {
		return base
	}
	fp := &fallbackProvider{
		Provider: base,
		id:       spec.id,
		cfg:      spec.cfg,
		cfgFn:    spec.cfgFn,
		creds:    spec.creds,
		retry:    spec.retry,
		windows:  contextWindows(spec.cfg.Models),
		cacheDir: filepath.Join(spec.cfg.Home, "cache"),
		onNotice: spec.creds.onNotice,
	}
	if sender, ok := base.(model.ImageSender); ok {
		return fallbackImageProvider{fallbackProvider: fp, sender: sender}
	}
	return fp
}

func shouldWrapFallback(id string, cfg config.Config, creds *credentials, live bool) bool {
	if live && creds != nil && creds.store != nil {
		return true
	}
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
	cfg := p.currentConfig()
	if cfg.UsageReservePct > 0 && p.creds != nil {
		p.creds.triggerQuotaRefresh(cfg)
	}
	plan := p.buildPlan(ctx, cfg, req.Model)
	if !p.needsRouter(ctx, cfg, plan) {
		return p.Provider.Stream(ctx, req)
	}
	router := p.creds.ensureRouter(cfg)
	fctx := fallbackContextOf(ctx)
	onNotice := p.onNotice
	if fctx.onNotice != nil {
		onNotice = fctx.onNotice
	}
	out := model.NewEventStream(ctx, 32)
	go p.executeStream(ctx, fallbackStream{router: router, plan: plan, req: req, onNotice: onNotice, onServed: fctx.onServed, out: out})
	return out, nil
}

func (p *fallbackProvider) executeStream(ctx context.Context, job fallbackStream) {
	emittedError := false
	emit := func(ev model.Event) {
		if _, isErr := ev.(model.Error); isErr {
			emittedError = true
		}
		job.out.Emit(ev)
	}
	outcome, err := job.router.Execute(ctx, job.plan, job.req, fallback.Callbacks{
		Open:               p.openLeaseStream,
		Emit:               emit,
		OnNotice:           job.onNotice,
		SkipTransientRetry: true,
	})
	if err == nil && job.onServed != nil && outcome.ServingProvider != "" && outcome.ServingModel != "" {
		job.onServed(outcome.ServingProvider, outcome.ServingModel)
	}
	if err != nil && !emittedError {
		job.out.Emit(streamErrorOf(err))
	}
	job.out.Finish(nil)
}

func streamErrorOf(err error) model.Error {
	if exhausted, ok := errors.AsType[*fallback.ExhaustedError](err); ok {
		return exhausted.ModelError()
	}
	if httpErr, ok := errors.AsType[*model.HTTPError](err); ok {
		return model.Error{Err: err, Message: err.Error(), Status: httpErr.Status}
	}
	return model.Error{Err: err, Message: err.Error()}
}

func (p *fallbackProvider) needsRouter(ctx context.Context, cfg config.Config, plan fallback.Plan) bool {
	if len(plan.SameModelAlternates) > 0 || len(plan.FallbackChain) > 0 {
		return true
	}
	slots, err := p.creds.store.StoredSlots(ctx, p.id)
	if err == nil && len(slots) > 1 {
		return true
	}
	return plan.Role != "" && plan.Role != "lead" && plan.Role != "default" && cfg.UsageReservePct > 0
}

func (p *fallbackProvider) buildPlan(ctx context.Context, cfg config.Config, modelName string) fallback.Plan {
	fctx := fallbackContextOf(ctx)
	reserve := cfg.UsageReservePct
	primary := p.candidateFor(cfg, p.id, modelName)
	role := cmp.Or(fctx.role, "default")
	return fallback.Plan{
		SessionID:     cmp.Or(fctx.sessionID, p.id),
		Role:          role,
		ReservePct:    &reserve,
		Primary:       primary,
		FallbackChain: p.presetFallbackCandidates(cfg, primary, role),
		RevertPolicy:  fallback.RevertCooldownExpiry,
	}
}

func (p *fallbackProvider) presetFallbackCandidates(cfg config.Config, primary fallback.Candidate, role string) []fallback.Candidate {
	if cfg.Preset == "" {
		return nil
	}
	preset, ok := cfg.LookupPreset(cfg.Preset, authenticatedProvidersOf(p.creds.store)...)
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
		out = append(out, p.candidateFor(cfg, prov, mod))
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

func (p *fallbackProvider) candidateFor(cfg config.Config, providerID, modelName string) fallback.Candidate {
	spec := cfg.Providers[providerID]
	wire := cmp.Or(spec.Wire, defaultWireFor(providerID))
	var efforts []string
	if modelSpec, ok := cfg.Models[providerID+"/"+modelName]; ok && len(modelSpec.Efforts) > 0 {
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
	provider := p.buildLeasedProviderWithRetry(target.Provider, lease, leaseRetryOptions(p.retry))
	return provider.Stream(ctx, req)
}

func leaseRetryOptions(base model.RetryOptions) model.RetryOptions {
	var skip atomic.Bool
	var slotStatus atomic.Int32
	var slotDelay atomic.Int64
	origOnRetry := base.OnRetry
	origSleep := base.Sleep
	out := base
	out.OnRetry = func(attempt int, verdict model.Verdict, status int, delay time.Duration) {
		if status == http.StatusTooManyRequests || status == 529 {
			skip.Store(true)
			slotStatus.Store(int32(status))
			if attempt == 1 && delay >= 1500*time.Millisecond {
				slotDelay.Store(int64(delay))
			}
			return
		}
		if origOnRetry != nil {
			origOnRetry(attempt, verdict, status, delay)
		}
	}
	out.Sleep = func(sleepCtx context.Context, delay time.Duration) error {
		if skip.Load() {
			return &model.HTTPError{
				Status:     int(slotStatus.Load()),
				RetryAfter: time.Duration(slotDelay.Load()),
				Err:        errors.New("slot rotation"),
			}
		}
		if origSleep != nil {
			return origSleep(sleepCtx, delay)
		}
		return sleepRetryWait(sleepCtx, delay)
	}
	return out
}

func sleepRetryWait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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

func (p *fallbackProvider) buildLeasedProviderWithRetry(providerID string, lease pool.Lease, retry model.RetryOptions) model.Provider {
	cfg := p.currentConfig()
	tokenFn := func(context.Context) (string, error) { return lease.Bearer, nil }
	windows := contextWindows(cfg.Models)[providerID]
	if spec, ok := cfg.Providers[providerID]; ok {
		return buildDeclarativeProvider(spec, tokenFn, retry, windows)
	}
	if builder, ok := builtinLeasedBuilders[providerID]; ok {
		return builder(leasedProviderSpec{
			lease:    lease,
			tokenFn:  tokenFn,
			retry:    retry,
			windows:  windows,
			cacheDir: p.cacheDir,
		})
	}
	return openai.New(openai.Config{APIKey: tokenFn, Retry: retry, ContextWindows: windows})
}
