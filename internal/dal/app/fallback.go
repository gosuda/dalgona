package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/compat"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
)

type fallbackContextKey struct{}

type fallbackContext struct {
	sessionID string
	role      string
	preset    string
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
		if af.Preset != "" && v.preset == "" {
			v.preset = af.Preset
		}
		if af.OnServed != nil && v.onServed == nil {
			v.onServed = af.OnServed
		}
		return v
	}
	return fallbackContext{sessionID: af.SessionID, role: af.Role, preset: af.Preset, onNotice: af.OnNotice, onServed: af.OnServed}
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
	return providerCredentialCount(context.Background(), creds.store, id, cfg.Providers[id].APIKeyEnv) > 1
}

func providerCredentialCount(ctx context.Context, store *auth.Store, id, apiKeyEnv string) int {
	if store == nil {
		return 0
	}
	seen := make(map[string]struct{})
	if slots, err := store.StoredSlots(ctx, id); err == nil {
		for _, cred := range slots {
			seen[cred.IdentityKey()] = struct{}{}
		}
	}
	for _, cred := range store.EnvCredentials(id, apiKeyEnv) {
		seen[cred.IdentityKey()] = struct{}{}
	}
	return len(seen)
}

func (p *fallbackProvider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	search, ok := p.Provider.(model.WebSearcher)
	if !ok {
		return nil, model.ErrNoWebSearch
	}
	return search.WebSearch(ctx, id, query)
}

func (p *fallbackProvider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	cfg := p.currentConfig()
	if cfg.UsageReservePct > 0 && p.creds != nil {
		p.creds.triggerQuotaRefresh(cfg)
	}
	fctx := fallbackContextOf(ctx)
	plan := p.buildPlan(ctx, cfg, req.Model)
	if !p.needsRouter(ctx, cfg, plan) {
		sessionCtx := compat.WithSessionID(ctx, cmp.Or(fctx.sessionID, p.id))
		return p.Provider.Stream(sessionCtx, req)
	}
	router := p.creds.ensureRouter(cfg)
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
	if providerCredentialCount(ctx, p.creds.store, p.id, cfg.Providers[p.id].APIKeyEnv) > 1 {
		return true
	}
	return plan.Role != "" && plan.Role != "lead" && plan.Role != "default" && cfg.UsageReservePct > 0
}

func (p *fallbackProvider) buildPlan(ctx context.Context, cfg config.Config, modelName string) fallback.Plan {
	fctx := fallbackContextOf(ctx)
	reserve := cfg.UsageReservePct
	primary := p.candidateFor(cfg, p.id, modelName)
	role := cmp.Or(fctx.role, "default")
	presetName := cmp.Or(fctx.preset, cfg.Preset)
	return fallback.Plan{
		SessionID:           cmp.Or(fctx.sessionID, p.id),
		Role:                role,
		ReservePct:          &reserve,
		Primary:             primary,
		SameModelAlternates: p.sameModelAlternates(cfg, presetName, primary, role),
		FallbackChain:       p.presetFallbackCandidates(cfg, presetName, primary, role),
		AllowedProviders:    providerIDs(cfg),
		RevertPolicy:        fallback.RevertCooldownExpiry,
	}
}

func (p *fallbackProvider) sameModelAlternates(cfg config.Config, presetName string, primary fallback.Candidate, role string) []fallback.Candidate {
	var out []fallback.Candidate
	seen := map[string]bool{primary.Provider: true}
	for _, selector := range p.roleFallbackSelectors(cfg, presetName, role) {
		prov, mod, err := model.ParseModelID(selector)
		if err != nil || mod != "*" || seen[prov] {
			continue
		}
		seen[prov] = true
		out = append(out, p.candidateFor(cfg, prov, primary.Model))
	}
	for _, alt := range authenticatedProvidersOf(p.creds.store) {
		if seen[alt] {
			continue
		}
		if altModel, ok := p.hostEquivalentModel(cfg, primary, alt); ok {
			seen[alt] = true
			out = append(out, p.candidateFor(cfg, alt, altModel))
		}
	}
	return out
}

func (p *fallbackProvider) hostEquivalentModel(cfg config.Config, primary fallback.Candidate, altProvider string) (string, bool) {
	if _, ok := cfg.Models[altProvider+"/"+primary.Model]; ok {
		return primary.Model, true
	}
	return canonicalAlternateModel(primary.Provider, primary.Model, altProvider)
}

func (p *fallbackProvider) roleFallbackSelectors(cfg config.Config, presetName, role string) []string {
	if presetName == "" {
		return nil
	}
	preset, ok := cfg.LookupPreset(presetName, authenticatedProvidersOf(p.creds.store)...)
	if !ok {
		return nil
	}
	return roleFallbacksFor(preset, role)
}

func (p *fallbackProvider) presetFallbackCandidates(cfg config.Config, presetName string, primary fallback.Candidate, role string) []fallback.Candidate {
	rawList := p.roleFallbackSelectors(cfg, presetName, role)
	var out []fallback.Candidate
	for _, selector := range rawList {
		prov, mod, err := model.ParseModelID(selector)
		if err != nil || mod == "*" || (prov == primary.Provider && mod == primary.Model) {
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
	case "anthropic", "minimax", "zai":
		return config.WireAnthropicMessages
	case "openai", "chatgpt", "muse-code", "xai":
		return config.WireOpenAIResponses
	case "google", "antigravity":
		return "google"
	case "devin", "cursor":
		return providerID
	default:
		return config.WireChatCompletions
	}
}

func (p *fallbackProvider) openLeaseStream(ctx context.Context, target fallback.Candidate, lease pool.Lease, req model.Request) (model.Stream, error) {
	provider, err := p.buildLeasedProviderWithRetry(target.Provider, lease, leaseRetryOptions(p.retry), fallbackContextOf(ctx).sessionID)
	if err != nil {
		return nil, err
	}
	sessionCtx := compat.WithSessionID(ctx, cmp.Or(fallbackContextOf(ctx).sessionID, p.id))
	return provider.Stream(sessionCtx, req)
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

func (p *fallbackProvider) buildLeasedProviderWithRetry(providerID string, lease pool.Lease, retry model.RetryOptions, sessionID string) (model.Provider, error) {
	cfg := p.currentConfig()
	return buildProvider(providerBuildSpec{
		id:        providerID,
		cfg:       cfg,
		creds:     p.creds,
		retry:     retry,
		windows:   contextWindows(cfg.Models)[providerID],
		cacheDir:  p.cacheDir,
		sessionID: cmp.Or(sessionID, p.id),
		lease:     &lease,
	})
}

var vendorAliasMap = map[string]string{
	"x-ai":       "xai",
	"meta":       "muse-code",
	"moonshotai": "moonshot",
	"zai-org":    "zai",
	"z-ai":       "zai",
	"minimaxai":  "minimax",
}

func canonicalAlternateModel(primaryProvider, primaryModel, altProvider string) (string, bool) {
	vendor, bare := splitCanonicalModel(primaryProvider, primaryModel)
	if vendor == "" || bare == "" {
		return "", false
	}
	if altProvider == vendor {
		return bare, true
	}
	return alternateHostModel(vendor, bare, altProvider)
}

func splitCanonicalModel(provider, modelID string) (string, string) {
	if prefix, bare, ok := strings.Cut(modelID, "/"); ok {
		norm := strings.ToLower(strings.TrimSpace(prefix))
		if mapped, exists := vendorAliasMap[norm]; exists {
			norm = mapped
		}
		return norm, bare
	}
	if inferred := inferVendorFromModel(modelID); inferred != "" {
		return inferred, modelID
	}
	switch provider {
	case "chatgpt":
		return "openai", modelID
	case "antigravity":
		return "google", modelID
	case "kimi":
		return "moonshot", modelID
	default:
		return "", modelID
	}
}

var modelVendorPrefixes = []struct {
	prefix string
	vendor string
}{
	{"claude-", "anthropic"},
	{"gpt-", "openai"},
	{"o1", "openai"},
	{"o3", "openai"},
	{"o4", "openai"},
	{"codex-", "openai"},
	{"gemini-", "google"},
	{"grok-", "xai"},
	{"deepseek-", "deepseek"},
	{"muse-", "muse-code"},
	{"glm-", "zai"},
	{"minimax-", "minimax"},
	{"qwen", "qwen"},
	{"kimi-", "moonshot"},
}

func inferVendorFromModel(modelID string) string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	for _, entry := range modelVendorPrefixes {
		if strings.HasPrefix(lower, entry.prefix) {
			return entry.vendor
		}
	}
	return ""
}

var (
	openRouterPrefixes = map[string]string{
		"openai":    "openai/",
		"anthropic": "anthropic/",
		"google":    "google/",
		"deepseek":  "deepseek/",
		"xai":       "x-ai/",
	}
	commandCodePrefixes = map[string]string{
		"openai":    "",
		"anthropic": "",
		"deepseek":  "deepseek/",
		"google":    "google/",
		"xai":       "xai/",
		"muse-code": "meta/",
		"moonshot":  "moonshotai/",
		"zai":       "zai-org/",
		"minimax":   "minimaxai/",
		"qwen":      "qwen/",
	}
	openCodeGoHosted = map[string]bool{
		"kimi-k2.7-code":             true,
		"deepseek-v4-pro":            true,
		"deepseek-flash":             true,
		"deepseek-v4-flash":          true,
		"gemini-4-argon":             true,
		"claude-haiku-5-5":           true,
		"muse-spark-1.3-contributor": true,
		"minimax-m3":                 true,
		"grok-4.6":                   true,
		"gpt-5.6-luna":               true,
		"gpt-6-luna":                 true,
	}
	mirrorHostVendor = map[string]string{
		"chatgpt":     "openai",
		"antigravity": "google",
	}
)

func alternateHostModel(vendor, bare, altProvider string) (string, bool) {
	if wantVendor, ok := mirrorHostVendor[altProvider]; ok {
		return bare, vendor == wantVendor
	}
	switch altProvider {
	case "kimi":
		return bare, vendor == "moonshot" && strings.EqualFold(bare, "kimi-k2.7-code")
	case "openrouter":
		prefix, ok := openRouterPrefixes[vendor]
		return prefix + bare, ok
	case "commandcode":
		prefix, ok := commandCodePrefixes[vendor]
		return prefix + bare, ok
	case "opencode-go":
		return bare, openCodeGoHosted[strings.ToLower(bare)]
	case "copilot", "cursor":
		_, ok := model.Capabilities(altProvider, bare)
		return bare, ok
	default:
		return "", false
	}
}
