package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/chatcompat"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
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

type credentials struct {
	store       *auth.Store
	product     config.Product
	log         *slog.Logger
	providers   func(string) (oauth.Provider, bool)
	quotas      *auth.QuotaFetcher
	onNotice    func(string)
	mu          sync.Mutex
	sources     map[string]*sourceEntry
	pool        *pool.Pool
	router      *fallback.Router
	quotaCtx    context.Context
	cancelQuota context.CancelFunc
	quotaWG     sync.WaitGroup
	quotaMu     sync.Mutex
	quotaActive bool
	quotaNext   time.Time
}

type sourceEntry struct {
	source *oauth.Source
	stored auth.Credential
	saving auth.Credential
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

func newCredentials(store *auth.Store, product config.Product, logger *slog.Logger, lookups ...func(string) (oauth.Provider, bool)) *credentials {
	lookup := oauth.ProviderByID
	if len(lookups) > 0 && lookups[0] != nil {
		lookup = lookups[0]
	}
	quotaCtx, cancelQuota := context.WithCancel(context.Background())
	return &credentials{
		store: store, product: cmp.Or(product, config.ProductDalgona), log: cmp.Or(logger, slog.Default()),
		providers: lookup, quotas: auth.NewQuotaFetcher(auth.QuotaOptions{Store: store}), sources: make(map[string]*sourceEntry),
		quotaCtx: quotaCtx, cancelQuota: cancelQuota,
	}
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
	var remaining func(string, string) (int, bool)
	if c.quotas != nil {
		remaining = c.quotas.CachedRemainingPct
	}
	c.pool = pool.New(pool.Options{
		Store:          c.store,
		Lookup:         c.providers,
		ReservePct:     cfg.UsageReservePct,
		DisableReserve: cfg.UsageReservePct == 0,
		RemainingPct:   remaining,
	})
	c.router = fallback.NewRouter(c.pool)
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

func (c *credentials) chatgptToken(ctx context.Context) (oauth.Token, error) {
	return c.source(ctx, "chatgpt").Token(ctx)
}

func (c *credentials) access(provider string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) { return c.source(ctx, provider).Access(ctx) }
}

func (c *credentials) source(ctx context.Context, provider string) *oauth.Source {
	stored, err := c.stored(ctx, provider, "")
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.sources[provider]; ok && err == nil && (entry.stored == stored || entry.saving == stored) {
		return entry.source
	}
	entry := &sourceEntry{stored: stored}
	definition, _ := c.providers(provider)
	load := func(ctx context.Context) (oauth.Token, error) {
		credential, err := c.stored(ctx, provider, "")
		if err != nil {
			return oauth.Token{}, err
		}
		return tokenFrom(credential)
	}
	save := func(_ context.Context, token oauth.Token) error {
		return c.saveCredential(entry, provider, credentialFrom(token))
	}
	entry.source = oauth.NewSource(definition, load, save)
	c.sources[provider] = entry
	return entry.source
}

func (c *credentials) saveCredential(entry *sourceEntry, provider string, credential auth.Credential) error {
	c.mu.Lock()
	expected := entry.stored
	entry.saving = credential
	c.mu.Unlock()
	written, err := c.store.SetCredentialIfUnchanged(provider, expected, credential)
	c.mu.Lock()
	if written {
		entry.stored = credential
	}
	entry.saving = auth.Credential{}
	c.mu.Unlock()
	return err
}

func (c *credentials) devinKey(ctx context.Context) (string, error) {
	credential, err := c.stored(ctx, "devin", "")
	if err == nil && credential.Type == "api_key" && credential.Key != "" {
		return credential.Key, nil
	}
	return c.source(ctx, "devin").Access(ctx)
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
	return c.source(ctx, "anthropic").Access(ctx)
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

func (o keyOverride) xaiKey(c *credentials) func(context.Context) (string, error) {
	if o.key != "" && o.provider == "xai" {
		return func(context.Context) (string, error) { return o.key, nil }
	}
	return func(ctx context.Context) (string, error) {
		credential, err := c.stored(ctx, "xai", "")
		if err != nil {
			return "", err
		}
		if credential.Type == "oauth" && credential.Refresh != "" {
			return c.source(ctx, "xai").Access(ctx)
		}
		if key := cmp.Or(credential.Key, credential.Access); key != "" {
			return key, nil
		}
		return "", fmt.Errorf("xai credential has no key; run %s login xai", c.product)
	}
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

func (c *credentials) build(cfg config.Config, cfgFn func() config.Config, onRetry agent.RetryFunc, override keyOverride) (*model.Registry, error) {
	retry := model.DefaultRetryOptions()
	retry.StartTimeout, retry.IdleTimeout, retry.OnRetry = cfg.StreamStartTimeout, cfg.StreamIdleTimeout, onRetry
	windows := contextWindows(cfg.Models)
	cacheDir := filepath.Join(cfg.Home, "cache")
	providers := map[string]model.Provider{
		"openai":      openai.New(openai.Config{APIKey: override.apiKey(c, "openai", ""), Retry: retry, ContextWindows: windows["openai"]}),
		"anthropic":   anthropic.New(anthropic.Config{Token: override.tokenFor("anthropic", c.anthropicToken), APIKey: override.anthropicKey(c), Retry: retry, ContextWindows: windows["anthropic"]}),
		"google":      google.New(google.Config{APIKey: override.apiKey(c, "google", ""), Retry: retry, ContextWindows: windows["google"]}),
		"chatgpt":     chatgpt.New(chatgpt.Config{Token: c.chatgptToken, Retry: retry, ContextWindows: windows["chatgpt"], CacheDir: cacheDir, Logger: c.log}),
		"copilot":     copilot.New(copilot.Config{Token: c.access("copilot"), Retry: retry, ContextWindows: windows["copilot"]}),
		"antigravity": antigravity.New(antigravity.Config{Token: c.access("antigravity"), Retry: retry, ContextWindows: windows["antigravity"]}),
		"cursor":      cursor.New(cursor.Config{Token: c.access("cursor"), Retry: retry, ContextWindows: windows["cursor"]}),
		"devin":       devin.New(devin.Config{APIKey: c.devinKey, Retry: retry, ContextWindows: windows["devin"]}),
		"muse-code":   openai.New(openai.Config{BaseURL: "https://api.meta.ai/v1", APIKey: override.apiKey(c, "muse-code", ""), DisableCustomTools: true, OmitToolChoice: true, Retry: retry, ContextWindows: windows["muse-code"]}),
		"xai":         openai.New(openai.Config{BaseURL: "https://api.x.ai/v1", APIKey: override.xaiKey(c), OmitReasoningSummary: true, Retry: retry, ContextWindows: windows["xai"]}),
		"zai":         zai.New(zai.Config{APIKey: override.apiKey(c, "zai", ""), Retry: retry, ContextWindows: windows["zai"]}),
	}
	envs := make(map[string]string, len(cfg.Providers))
	for id, spec := range cfg.Providers {
		envs[id] = spec.APIKeyEnv
		providers[id] = buildDeclarativeProvider(spec, override.apiKey(c, id, spec.APIKeyEnv), retry, windows[id])
	}
	overrides := modelCapabilityOverrides(cfg.Models)
	registry := model.NewRegistry()
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(providers)) {
		provider := providers[id]
		if override.key == "" {
			provider = wrapFallbackProvider(provider, fallbackWrap{id: id, cfg: cfg, cfgFn: cfgFn, creds: c, retry: retry})
		}
		provider = wrapModelOverrides(provider, overrides[id])
		if id != override.provider && !c.usable(id, envs[id]) {
			provider = unlisted{Provider: provider, id: id, log: c.log}
		}
		errs = append(errs, registry.Register(id, provider))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("provider registry: %w", err)
	}
	return registry, nil
}

func buildDeclarativeProvider(spec config.ProviderSpec, apiKey func(context.Context) (string, error), retry model.RetryOptions, windows map[string]int) model.Provider {
	switch spec.Wire {
	case config.WireOpenAIResponses:
		return openai.New(openai.Config{BaseURL: spec.BaseURL, APIKey: apiKey, Retry: retry, ContextWindows: windows})
	case config.WireAnthropicMessages:
		return anthropic.New(anthropic.Config{BaseURL: spec.BaseURL, APIKey: apiKey, Retry: retry, ContextWindows: windows})
	default:
		return chatcompat.New(chatcompat.Config{BaseURL: spec.BaseURL, APIKey: apiKey, APIKeyEnv: spec.APIKeyEnv, Retry: retry, ContextWindows: windows})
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
	ids := []string{"anthropic", "antigravity", "chatgpt", "copilot", "cursor", "devin", "google", "muse-code", "openai", "xai", "zai"}
	for id := range cfg.Providers {
		ids = append(ids, strings.ToLower(strings.TrimSpace(id)))
	}
	slices.Sort(ids)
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
