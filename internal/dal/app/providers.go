package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/model/antigravity"
	"github.com/gosuda/dalgona/internal/dal/model/chatgpt"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
	"github.com/gosuda/dalgona/internal/dal/model/compat"
	"github.com/gosuda/dalgona/internal/dal/model/copilot"
	"github.com/gosuda/dalgona/internal/dal/model/cursor"
	"github.com/gosuda/dalgona/internal/dal/model/devin"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	"github.com/gosuda/dalgona/internal/dal/model/google"
	"github.com/gosuda/dalgona/internal/dal/model/musecode"
	"github.com/gosuda/dalgona/internal/dal/model/zai"
	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/dalgona/llm/anthropic"
	"github.com/gosuda/dalgona/llm/chatcompat"
	"github.com/gosuda/dalgona/llm/openai"
)

type credentials struct {
	store       *auth.Store
	product     config.Product
	log         *slog.Logger
	quotas      *auth.QuotaFetcher
	onNotice    func(string)
	baseURLs    map[string]string
	mu          sync.Mutex
	pool        *pool.Pool
	router      *fallback.Router
	quotaCtx    context.Context
	cancelQuota context.CancelFunc
	quotaWG     sync.WaitGroup
	quotaMu     sync.Mutex
	quotaActive bool
	quotaNext   time.Time
}

type unlisted struct {
	model.Provider
	id  string
	log *slog.Logger
}

func (u unlisted) Models(context.Context) ([]model.Model, error) {
	u.log.Debug("app: model listing skipped a provider without a credential", "provider", u.id)
	return nil, nil
}

func authenticatedProvidersOf(store *auth.Store) []string {
	if store == nil {
		return nil
	}
	return auth.AuthenticatedProviders(store)
}

func newCredentials(store *auth.Store, product config.Product, logger *slog.Logger, lookups ...func(string) (oauth.Provider, bool)) *credentials {
	lookup := oauth.ProviderByID
	if len(lookups) > 0 && lookups[0] != nil {
		lookup = lookups[0]
	}
	quotaCtx, cancelQuota := context.WithCancel(context.Background())
	c := &credentials{
		store:       store,
		product:     cmp.Or(product, config.ProductDalgona),
		log:         cmp.Or(logger, slog.Default()),
		quotaCtx:    quotaCtx,
		cancelQuota: cancelQuota,
	}
	c.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:   store,
		Refresh: c.refreshQuotaCredential,
	})
	c.pool = pool.New(pool.Options{
		Store:        store,
		Lookup:       lookup,
		RemainingPct: c.cachedRemainingPct,
	})
	return c
}

func (c *credentials) cachedRemainingPct(provider, slotID string) (int, bool) {
	if c.quotas == nil {
		return 0, false
	}
	return c.quotas.CachedRemainingPct(provider, slotID)
}

func (c *credentials) refreshQuotaCredential(ctx context.Context, provider string, cred auth.Credential) (auth.Credential, error) {
	if cred.Type != "oauth" || c.store == nil {
		return cred, nil
	}
	slots, err := c.store.StoredSlots(ctx, provider)
	if err != nil {
		return auth.Credential{}, err
	}
	targetKey := cred.IdentityKey()
	for idx, slot := range slots {
		if slot.IdentityKey() == targetKey {
			return c.pool.EnsureFresh(ctx, provider, idx)
		}
	}
	if !isQuotaExpired(cred, time.Now()) {
		return cred, nil
	}
	return auth.Credential{}, fmt.Errorf("%s credential expired and has no refreshable slot", provider)
}

func isQuotaExpired(cred auth.Credential, now time.Time) bool {
	if cred.Expires == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, cred.Expires)
	if err != nil {
		return false
	}
	return !expires.After(now)
}

func (c *credentials) close() {
	if c == nil {
		return
	}
	if c.cancelQuota != nil {
		c.cancelQuota()
	}
	c.quotaWG.Wait()
}

func (c *credentials) triggerQuotaRefresh(cfg config.Config) {
	if c == nil || cfg.UsageReservePct <= 0 || c.quotas == nil || c.quotaCtx == nil {
		return
	}
	now := time.Now()
	c.quotaMu.Lock()
	if c.quotaActive || now.Before(c.quotaNext) || c.quotaCtx.Err() != nil {
		c.quotaMu.Unlock()
		return
	}
	c.quotaActive = true
	quotas := c.quotas
	c.quotaWG.Add(1)
	c.quotaMu.Unlock()
	go func() {
		defer c.quotaWG.Done()
		defer func() {
			c.quotaMu.Lock()
			c.quotaActive = false
			c.quotaNext = time.Now().Add(auth.DefaultQuotaCacheTTL)
			c.quotaMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(c.quotaCtx, auth.DefaultQuotaTimeout*2)
		defer cancel()
		_ = quotas.FetchAll(ctx, nil, false)
	}()
}

func (c *credentials) ensureRouter(cfg config.Config) *fallback.Router {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.router != nil {
		return c.router
	}
	c.router = fallback.NewRouter(c.pool, fallback.WithProduct(c.product), fallback.WithAllowedProviders(providerIDs(cfg)...))
	return c.router
}

func (c *credentials) stored(ctx context.Context, provider, env string) (auth.Credential, error) {
	credential, err := c.store.TokenWithEnv(ctx, provider, env)
	if errors.Is(err, auth.ErrNoCredential) {
		return auth.Credential{}, fmt.Errorf("%w; run %s login %s", err, c.product, provider)
	}
	if err != nil {
		return auth.Credential{}, fmt.Errorf("%s credential: %w", provider, err)
	}
	return credential, nil
}

func (c *credentials) ensureFreshPrimary(ctx context.Context, provider string) (auth.Credential, error) {
	if cred, ok := c.store.EnvCredential(provider, ""); ok {
		return cred, nil
	}
	cred, err := c.pool.EnsureFresh(ctx, provider, 0)
	if errors.Is(err, auth.ErrNoCredential) {
		return auth.Credential{}, fmt.Errorf("%w for %s; run %s login %s", auth.ErrNoCredential, provider, c.product, provider)
	}
	if err != nil {
		return auth.Credential{}, fmt.Errorf("%s credential: %w", provider, err)
	}
	return cred, nil
}

func (c *credentials) usable(provider, env string) bool {
	credential, err := c.store.TokenWithEnv(context.Background(), provider, env)
	return err == nil && cmp.Or(credential.Key, credential.Access, credential.Refresh) != ""
}

func (c *credentials) apiKey(provider, env string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		credential, err := c.stored(ctx, provider, env)
		if err != nil {
			return "", err
		}
		if key := cmp.Or(credential.Key, credential.Access); key != "" {
			return key, nil
		}
		return "", fmt.Errorf("%s credential has no key; run %s login %s", provider, c.product, provider)
	}
}

func (c *credentials) bearer(provider string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		credential, err := c.ensureFreshPrimary(ctx, provider)
		if err != nil {
			return "", err
		}
		secret := cmp.Or(credential.Key, credential.Access)
		if credential.Type == "oauth" {
			secret = cmp.Or(credential.Access, credential.Key)
		}
		if secret != "" {
			return secret, nil
		}
		return "", fmt.Errorf("%s credential has no key; run %s login %s", provider, c.product, provider)
	}
}

func (c *credentials) chatgptToken(ctx context.Context) (oauth.Token, error) {
	credential, err := c.ensureFreshPrimary(ctx, "chatgpt")
	if err != nil {
		return oauth.Token{}, err
	}
	return tokenFrom(credential)
}

func (c *credentials) access(provider string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		credential, err := c.ensureFreshPrimary(ctx, provider)
		if err != nil {
			return "", err
		}
		if secret := cmp.Or(credential.Access, credential.Key); secret != "" {
			return secret, nil
		}
		return "", fmt.Errorf("%s credential has no token; run %s login %s", provider, c.product, provider)
	}
}

func (c *credentials) anthropicToken(ctx context.Context) (string, error) {
	credential, err := c.store.TokenWithEnv(ctx, "anthropic", "")
	if err != nil {
		if errors.Is(err, auth.ErrNoCredential) {
			return "", nil
		}
		return "", err
	}
	if credential.Type != "oauth" || credential.Refresh == "" {
		return "", nil
	}
	fresh, err := c.ensureFreshPrimary(ctx, "anthropic")
	if err != nil {
		return "", err
	}
	return fresh.Access, nil
}

func (o keyOverride) anthropicKey(c *credentials) func(context.Context) (string, error) {
	if o.key != "" && o.provider == "anthropic" {
		return func(context.Context) (string, error) { return o.key, nil }
	}
	return func(ctx context.Context) (string, error) {
		credential, err := c.stored(ctx, "anthropic", "")
		if err != nil {
			return "", err
		}
		return credential.Key, nil
	}
}

func (o keyOverride) devinKey(c *credentials) func(context.Context) (string, error) {
	if o.key != "" && o.provider == "devin" {
		return func(context.Context) (string, error) { return o.key, nil }
	}
	return c.bearer("devin")
}

func tokenFrom(credential auth.Credential) (oauth.Token, error) {
	token := oauth.Token{
		Access:  cmp.Or(credential.Access, credential.Key),
		Refresh: credential.Refresh,
		Account: cmp.Or(credential.AccountID, credential.Account),
		Email:   credential.Email,
		OrgID:   credential.OrgID,
		OrgName: credential.OrgName,
	}
	if credential.Expires == "" {
		return token, nil
	}
	expires, err := time.Parse(time.RFC3339, credential.Expires)
	if err != nil {
		return oauth.Token{}, fmt.Errorf("credential expiry: %w", err)
	}
	token.Expires = expires
	return token, nil
}

func credentialFrom(token oauth.Token) auth.Credential {
	credential := auth.Credential{
		Type:    "oauth",
		Access:  token.Access,
		Refresh: token.Refresh,
		Account: token.Account,
		Email:   token.Email,
		OrgID:   token.OrgID,
		OrgName: token.OrgName,
	}
	if !token.Expires.IsZero() {
		credential.Expires = token.Expires.UTC().Format(time.RFC3339)
	}
	return credential
}

func (c *credentials) registry(cfg config.Config, onRetry agent.RetryFunc) (*model.Registry, error) {
	return c.build(cfg, nil, onRetry, keyOverride{})
}

func (c *credentials) registryLive(cfgFn func() config.Config, onRetry agent.RetryFunc) (*model.Registry, error) {
	return c.build(cfgFn(), cfgFn, onRetry, keyOverride{})
}

func (c *credentials) registryWithKey(cfg config.Config, provider, key string) (*model.Registry, error) {
	return c.build(cfg, nil, nil, keyOverride{provider: provider, key: key})
}

type keyOverride struct {
	provider string
	key      string
}

func (o keyOverride) tokenFor(provider string, token func(context.Context) (string, error)) func(context.Context) (string, error) {
	if o.key != "" && o.provider == provider {
		return nil
	}
	return token
}

func (o keyOverride) apiKey(c *credentials, provider, env string) func(context.Context) (string, error) {
	if o.key == "" || provider != o.provider {
		return c.apiKey(provider, env)
	}
	return func(context.Context) (string, error) { return o.key, nil }
}

type providerBuildSpec struct {
	id        string
	cfg       config.Config
	creds     *credentials
	retry     model.RetryOptions
	windows   map[string]int
	cacheDir  string
	sessionID string
	override  keyOverride
	lease     *pool.Lease
}

func (s providerBuildSpec) keyFunc(env string) func(context.Context) (string, error) {
	if s.lease != nil {
		bearer := s.lease.Bearer
		return func(context.Context) (string, error) { return bearer, nil }
	}
	if s.override.key != "" && s.override.provider == s.id {
		key := s.override.key
		return func(context.Context) (string, error) { return key, nil }
	}
	if env != "" {
		return s.creds.apiKey(s.id, env)
	}
	return s.creds.bearer(s.id)
}

func (s providerBuildSpec) oauthTokenFunc() func(context.Context) (string, error) {
	if s.lease != nil {
		bearer := s.lease.Bearer
		return func(context.Context) (string, error) { return bearer, nil }
	}
	return s.creds.access(s.id)
}

func (s providerBuildSpec) chatgptTokenFunc() func(context.Context) (oauth.Token, error) {
	if s.lease != nil {
		tok := oauth.Token{
			Access:  s.lease.Bearer,
			Account: cmp.Or(s.lease.Credential.AccountID, s.lease.Credential.Account),
		}
		return func(context.Context) (oauth.Token, error) { return tok, nil }
	}
	return s.creds.chatgptToken
}

func (s providerBuildSpec) baseURL() string {
	if s.creds == nil || len(s.creds.baseURLs) == 0 {
		return ""
	}
	return s.creds.baseURLs[s.id]
}

func buildProvider(spec providerBuildSpec) (model.Provider, error) {
	if decl, ok := spec.cfg.Providers[spec.id]; ok {
		return buildDeclarativeProvider(decl, spec), nil
	}
	if provider, ok := buildSpecialProvider(spec); ok {
		return provider, nil
	}
	if router, ok := compat.New(spec.id, compat.ProviderConfig{
		BaseURL:        spec.baseURL(),
		APIKey:         spec.keyFunc(""),
		Retry:          spec.retry,
		ContextWindows: spec.windows,
		SessionID:      spec.sessionID,
	}); ok {
		return router, nil
	}
	return nil, fmt.Errorf("%w: %s", fallback.ErrUnlistedProvider, spec.id)
}

var specialProviderBuilders = map[string]func(providerBuildSpec) model.Provider{
	"anthropic": buildAnthropicProvider,
	"chatgpt": func(spec providerBuildSpec) model.Provider {
		return chatgpt.New(chatgpt.Config{
			BaseURL:        spec.baseURL(),
			Token:          spec.chatgptTokenFunc(),
			Retry:          spec.retry,
			ContextWindows: spec.windows,
			CacheDir:       spec.cacheDir,
			Logger:         spec.creds.log,
		})
	},
	"google": func(spec providerBuildSpec) model.Provider {
		return google.New(google.Config{BaseURL: spec.baseURL(), APIKey: spec.keyFunc(""), Retry: spec.retry, ContextWindows: spec.windows})
	},
	"copilot": func(spec providerBuildSpec) model.Provider {
		return copilot.New(copilot.Config{BaseURL: spec.baseURL(), Token: spec.oauthTokenFunc(), Retry: spec.retry, ContextWindows: spec.windows})
	},
	"antigravity": func(spec providerBuildSpec) model.Provider {
		return antigravity.New(antigravity.Config{BaseURL: spec.baseURL(), Token: spec.oauthTokenFunc(), Retry: spec.retry, ContextWindows: spec.windows})
	},
	"cursor": func(spec providerBuildSpec) model.Provider {
		return cursor.New(cursor.Config{BaseURL: spec.baseURL(), Token: spec.oauthTokenFunc(), Retry: spec.retry, ContextWindows: spec.windows})
	},
	"devin": buildDevinProvider,
	"muse-code": func(spec providerBuildSpec) model.Provider {
		return musecode.New(musecode.Config{BaseURL: spec.baseURL(), APIKey: spec.keyFunc(""), Retry: spec.retry, ContextWindows: spec.windows, Product: spec.creds.product})
	},
	"zai": func(spec providerBuildSpec) model.Provider {
		return zai.New(zai.Config{CodingBaseURL: spec.baseURL(), APIKey: spec.keyFunc(""), Retry: spec.retry, ContextWindows: spec.windows})
	},
}

func buildSpecialProvider(spec providerBuildSpec) (model.Provider, bool) {
	builder, ok := specialProviderBuilders[spec.id]
	if !ok {
		return nil, false
	}
	return builder(spec), true
}

func buildDevinProvider(spec providerBuildSpec) model.Provider {
	keyFn := spec.keyFunc("")
	if spec.lease == nil {
		keyFn = spec.override.devinKey(spec.creds)
	}
	return devin.New(devin.Config{
		BaseURL:        spec.baseURL(),
		APIKey:         keyFn,
		Retry:          spec.retry,
		ContextWindows: spec.windows,
	})
}

func buildAnthropicProvider(spec providerBuildSpec) model.Provider {
	configDir := claudesubConfigDir(spec.cfg, spec.creds.store)
	api := anthropic.Config{BaseURL: spec.baseURL(), Retry: spec.retry, ContextWindows: spec.windows, LoginCommand: string(spec.creds.product) + " login anthropic"}
	if spec.lease != nil {
		return buildLeasedAnthropicProvider(spec, configDir, api)
	}
	if spec.override.key != "" && spec.override.provider == "anthropic" {
		api.APIKey = spec.override.apiKey(spec.creds, "anthropic", "")
		return anthropic.New(api)
	}
	api.Token = spec.creds.anthropicToken
	api.APIKey = spec.override.anthropicKey(spec.creds)
	sub := claudesub.New(claudesub.Config{
		ConfigDir:      configDir,
		Retry:          spec.retry,
		ContextWindows: spec.windows,
	})
	return anthropicDispatchProvider{creds: spec.creds, api: anthropic.New(api), sub: sub, baseDir: configDir}
}

func buildLeasedAnthropicProvider(spec providerBuildSpec, configDir string, api anthropic.Config) model.Provider {
	if isClaudeSubCredential(spec.lease.Credential) {
		return claudesub.New(claudesub.Config{
			ConfigDir:      claudesub.ResolveSlotConfigDir(configDir, spec.lease.Credential.IdentityKey()),
			Retry:          spec.retry,
			ContextWindows: spec.windows,
		})
	}
	if spec.lease.Credential.Type == "oauth" && spec.lease.Credential.Access != "" {
		api.Token = spec.keyFunc("")
	} else {
		api.APIKey = spec.keyFunc("")
	}
	return anthropic.New(api)
}

func isClaudeSubCredential(cred auth.Credential) bool {
	return cred.Type == "claudesub" || cred.Source == "claudesub"
}

func claudesubConfigDir(cfg config.Config, store *auth.Store) string {
	home := cfg.Home
	if home == "" && store != nil {
		home = store.Dir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "claudesub")
}

type anthropicDispatchProvider struct {
	creds   *credentials
	api     *anthropic.Provider
	sub     *claudesub.Provider
	baseDir string
}

func (p anthropicDispatchProvider) SendsImages() bool { return true }

func (p anthropicDispatchProvider) resolveClaudeSub(ctx context.Context) (auth.Credential, bool) {
	if p.creds == nil || p.creds.store == nil {
		return auth.Credential{}, false
	}
	cred, err := p.creds.store.TokenWithEnv(ctx, "anthropic", "")
	if err != nil || !isClaudeSubCredential(cred) {
		return auth.Credential{}, false
	}
	return cred, true
}

func (p anthropicDispatchProvider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	if _, ok := p.resolveClaudeSub(ctx); ok {
		return nil, model.ErrNoWebSearch
	}
	return p.api.WebSearch(ctx, id, query)
}

func (p anthropicDispatchProvider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if cred, ok := p.resolveClaudeSub(ctx); ok {
		dir := claudesub.ResolveSlotConfigDir(p.baseDir, cred.IdentityKey())
		return p.sub.StreamWith(ctx, req, claudesub.StreamOptions{ConfigDir: dir})
	}
	return p.api.Stream(ctx, req)
}

func (p anthropicDispatchProvider) Models(ctx context.Context) ([]model.Model, error) {
	if _, ok := p.resolveClaudeSub(ctx); ok {
		return p.sub.Models(ctx)
	}
	return p.api.Models(ctx)
}

func (c *credentials) build(cfg config.Config, cfgFn func() config.Config, onRetry agent.RetryFunc, override keyOverride) (*model.Registry, error) {
	retry := model.DefaultRetryOptions()
	retry.StartTimeout, retry.IdleTimeout, retry.OnRetry = cfg.StreamStartTimeout, cfg.StreamIdleTimeout, onRetry
	windows := contextWindows(cfg.Models)
	cacheDir := filepath.Join(cfg.Home, "cache")
	overrides := modelCapabilityOverrides(cfg.Models)
	registry := model.NewRegistry()
	var errs []error
	for _, id := range providerIDs(cfg) {
		provider, buildErr := buildProvider(providerBuildSpec{
			id:       id,
			cfg:      cfg,
			creds:    c,
			retry:    retry,
			windows:  windows[id],
			cacheDir: cacheDir,
			override: override,
		})
		if buildErr != nil {
			errs = append(errs, buildErr)
			continue
		}
		if override.key == "" {
			provider = wrapFallbackProvider(provider, fallbackWrap{id: id, cfg: cfg, cfgFn: cfgFn, creds: c, retry: retry})
		}
		provider = wrapModelOverrides(provider, overrides[id])
		envName := cfg.Providers[id].APIKeyEnv
		if id != override.provider && !c.usable(id, envName) {
			provider = unlisted{Provider: provider, id: id, log: c.log}
		}
		errs = append(errs, registry.Register(id, provider))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("provider registry: %w", err)
	}
	return registry, nil
}

func buildDeclarativeProvider(spec config.ProviderSpec, build providerBuildSpec) model.Provider {
	apiKey := build.keyFunc(spec.APIKeyEnv)
	switch spec.Wire {
	case config.WireOpenAIResponses:
		return openai.New(openai.Config{BaseURL: spec.BaseURL, APIKey: apiKey, ProviderID: build.id, Retry: build.retry, ContextWindows: build.windows})
	case config.WireAnthropicMessages:
		return anthropic.New(anthropic.Config{BaseURL: spec.BaseURL, APIKey: apiKey, ProviderID: build.id, Retry: build.retry, ContextWindows: build.windows})
	default:
		return chatcompat.New(chatcompat.Config{BaseURL: spec.BaseURL, APIKey: apiKey, APIKeyEnv: spec.APIKeyEnv, ProviderID: build.id, Retry: build.retry, ContextWindows: build.windows})
	}
}

type configuredModels struct {
	model.Provider
	overrides map[string]config.ModelSpec
}

type configuredImageModels struct {
	configuredModels
	sender model.ImageSender
}

func (c configuredImageModels) SendsImages() bool { return c.sender.SendsImages() }

func (c configuredModels) Models(ctx context.Context) ([]model.Model, error) {
	items, err := c.Provider.Models(ctx)
	if err != nil {
		return nil, err
	}
	for index := range items {
		if spec, ok := c.overrides[items[index].ID]; ok {
			items[index] = applyModelSpec(items[index], spec)
		}
	}
	return items, nil
}

func wrapModelOverrides(provider model.Provider, overrides map[string]config.ModelSpec) model.Provider {
	if len(overrides) == 0 {
		return provider
	}
	wrapped := configuredModels{Provider: provider, overrides: overrides}
	if sender, ok := provider.(model.ImageSender); ok {
		return configuredImageModels{configuredModels: wrapped, sender: sender}
	}
	return wrapped
}

func applyModelSpec(item model.Model, spec config.ModelSpec) model.Model {
	if spec.ContextWindow > 0 {
		item.Context = spec.ContextWindow
	}
	if spec.MaxOutput > 0 {
		item.MaxOutput = spec.MaxOutput
	}
	if len(spec.Efforts) > 0 {
		item.Efforts = slices.Clone(spec.Efforts)
	}
	if spec.Images != nil {
		item.Images = *spec.Images
	}
	if spec.ToolChoice != nil {
		item.ToolChoice = *spec.ToolChoice
	}
	return item
}

func modelCapabilityOverrides(models map[string]config.ModelSpec) map[string]map[string]config.ModelSpec {
	out := make(map[string]map[string]config.ModelSpec)
	for id, spec := range models {
		if spec.MaxOutput <= 0 && len(spec.Efforts) == 0 && spec.Images == nil && spec.ToolChoice == nil {
			continue
		}
		provider, name, err := model.ParseModelID(id)
		if err != nil {
			continue
		}
		if out[provider] == nil {
			out[provider] = make(map[string]config.ModelSpec)
		}
		out[provider][name] = spec
	}
	return out
}

func providerIDs(cfg config.Config) []string {
	ids := auth.Providers()
	for id := range cfg.Providers {
		ids = append(ids, strings.ToLower(strings.TrimSpace(id)))
	}
	slices.Sort(ids)
	ids = slices.DeleteFunc(ids, func(id string) bool {
		vendor, _ := decide.LookupVendor(id)
		return vendor.DecisionsOnly
	})
	return slices.Compact(ids)
}

func contextWindows(models map[string]config.ModelSpec) map[string]map[string]int {
	windows := make(map[string]map[string]int)
	for id, spec := range models {
		provider, name, err := model.ParseModelID(id)
		if err != nil || spec.ContextWindow <= 0 {
			continue
		}
		if windows[provider] == nil {
			windows[provider] = make(map[string]int)
		}
		windows[provider][name] = spec.ContextWindow
	}
	return windows
}
