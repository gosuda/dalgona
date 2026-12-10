package auth

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	QuotaStatusOK          = "ok"
	QuotaStatusUnavailable = "unavailable"
	DefaultQuotaCacheTTL   = 60 * time.Second
	DefaultQuotaTimeout    = 3 * time.Second
	maxQuotaResponseBytes  = 512 << 10
	quotaUserAgent         = "dalgona"
)

type QuotaSnapshot struct {
	Provider  string
	Account   string
	Status    string
	UsedPct   float64
	Remaining string
	ResetsAt  string
	CachedAt  time.Time
}

type QuotaOptions struct {
	Store     *Store
	Client    *http.Client
	Now       func() time.Time
	CacheTTL  time.Duration
	Timeout   time.Duration
	Endpoints map[string]string
}

type quotaCall struct {
	done chan struct{}
	snap QuotaSnapshot
}

type QuotaFetcher struct {
	store     *Store
	client    *http.Client
	now       func() time.Time
	ttl       time.Duration
	timeout   time.Duration
	endpoints map[string]string

	mu       sync.Mutex
	cache    map[string]QuotaSnapshot
	inflight map[string]*quotaCall
}

func NewQuotaFetcher(opts QuotaOptions) *QuotaFetcher {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = DefaultQuotaCacheTTL
	}
	timeout := opts.Timeout
	if timeout <= 0 || timeout > DefaultQuotaTimeout {
		timeout = DefaultQuotaTimeout
	}
	endpoints := make(map[string]string, len(opts.Endpoints))
	for id, raw := range opts.Endpoints {
		endpoints[strings.ToLower(strings.TrimSpace(id))] = strings.TrimSpace(raw)
	}
	return &QuotaFetcher{
		store:     opts.Store,
		client:    quotaHTTPClient(opts.Client, timeout),
		now:       now,
		ttl:       ttl,
		timeout:   timeout,
		endpoints: endpoints,
		cache:     make(map[string]QuotaSnapshot),
		inflight:  make(map[string]*quotaCall),
	}
}

func quotaHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport
	if base != nil && base.Transport != nil {
		transport = base.Transport
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type quotaTarget struct {
	provider string
	account  string
	cred     Credential
	hasCred  bool
}

func (f *QuotaFetcher) FetchAll(ctx context.Context, providers []string, refresh bool) []QuotaSnapshot {
	targets := f.resolveTargets(ctx, providers)
	results := make([]QuotaSnapshot, len(targets))
	var wg sync.WaitGroup
	for idx, target := range targets {
		wg.Go(func() {
			if !target.hasCred {
				results[idx] = unavailableSnapshot(target.provider, target.account, f.now())
				return
			}
			results[idx] = f.fetchTarget(ctx, target, refresh)
		})
	}
	wg.Wait()
	slices.SortFunc(results, compareQuotaSnapshots)
	return results
}

func compareQuotaSnapshots(a, b QuotaSnapshot) int {
	if c := cmp.Compare(a.Provider, b.Provider); c != 0 {
		return c
	}
	return cmp.Compare(a.Account, b.Account)
}

func (f *QuotaFetcher) FetchProvider(ctx context.Context, provider string, refresh bool) QuotaSnapshot {
	id := strings.ToLower(strings.TrimSpace(provider))
	cred, ok := f.primaryCredential(ctx, id)
	if !ok {
		return unavailableSnapshot(id, "", f.now())
	}
	return f.FetchCredential(ctx, id, cred, refresh)
}

func (f *QuotaFetcher) FetchCredential(ctx context.Context, provider string, cred Credential, refresh bool) QuotaSnapshot {
	id := strings.ToLower(strings.TrimSpace(provider))
	return f.fetchTarget(ctx, quotaTarget{
		provider: id,
		account:  cred.DisplayLabel(0),
		cred:     cred,
		hasCred:  true,
	}, refresh)
}

func (f *QuotaFetcher) fetchTarget(ctx context.Context, target quotaTarget, refresh bool) QuotaSnapshot {
	id := strings.ToLower(strings.TrimSpace(target.provider))
	account := cmp.Or(target.account, target.cred.DisplayLabel(0))
	key := quotaCacheKey(id, target.cred.IdentityKey())
	if !refresh {
		if cached, ok := f.cachedFresh(key); ok {
			cached.Account = account
			return cached
		}
	}
	call, leader := f.joinInflight(key)
	if !leader {
		snap := waitQuotaCall(ctx, call, id, account, f.now())
		snap.Account = account
		return snap
	}
	snap := f.fetchUncached(ctx, id, account, target.cred)
	f.finishInflight(key, call, snap)
	return snap
}

func (f *QuotaFetcher) CachedRemainingPct(provider, slotID string) (int, bool) {
	id := strings.ToLower(strings.TrimSpace(provider))
	identity := strings.TrimPrefix(slotID, id+":")
	if snap, ok := f.cachedFresh(quotaCacheKey(id, identity)); ok && snap.Status == QuotaStatusOK {
		return remainingPctOf(snap.UsedPct), true
	}
	return f.cachedProviderFallbackPct(id, identity)
}

func (f *QuotaFetcher) cachedProviderFallbackPct(id, identity string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	prefix := id + "|"
	matches := 0
	var matched QuotaSnapshot
	for key, snap := range f.cache {
		if strings.HasPrefix(key, prefix) && snap.Status == QuotaStatusOK && now.Sub(snap.CachedAt) < f.ttl {
			matched = snap
			matches++
		}
	}
	if matches == 1 || (identity == "" && matches > 0) {
		return remainingPctOf(matched.UsedPct), true
	}
	return 0, false
}

func remainingPctOf(usedPct float64) int {
	remaining := int(math.Floor(100 - usedPct))
	return min(max(remaining, 0), 100)
}

func (f *QuotaFetcher) resolveTargets(ctx context.Context, providers []string) []quotaTarget {
	if len(providers) > 0 {
		return f.targetsForProviders(ctx, providers)
	}
	return f.targetsFromStore(ctx)
}

func (f *QuotaFetcher) targetsForProviders(ctx context.Context, providers []string) []quotaTarget {
	seen := make(map[string]bool, len(providers))
	var targets []quotaTarget
	for _, raw := range providers {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		targets = append(targets, f.targetsForOne(ctx, id)...)
	}
	return targets
}

func (f *QuotaFetcher) targetsFromStore(ctx context.Context) []quotaTarget {
	seen := map[string]bool{}
	var targets []quotaTarget
	if f.store != nil {
		for _, entry := range f.store.Entries() {
			id := strings.ToLower(strings.TrimSpace(entry.ID))
			if !hasQuotaAdapter(id) {
				continue
			}
			seen[id] = true
			targets = append(targets, f.targetsForOne(ctx, id)...)
		}
	}
	for _, id := range QuotaProviders() {
		if seen[id] {
			continue
		}
		if cred, ok := f.envCredential(id); ok {
			targets = append(targets, quotaTarget{provider: id, account: cred.DisplayLabel(0), cred: cred, hasCred: true})
		}
	}
	return targets
}

func (f *QuotaFetcher) targetsForOne(ctx context.Context, provider string) []quotaTarget {
	if f.store == nil {
		return []quotaTarget{{provider: provider}}
	}
	slots, err := f.store.StoredSlots(ctx, provider)
	if err == nil && len(slots) > 0 {
		out := make([]quotaTarget, 0, len(slots))
		for idx, cred := range slots {
			out = append(out, quotaTarget{provider: provider, account: cred.DisplayLabel(idx), cred: cred, hasCred: true})
		}
		return out
	}
	if cred, ok := f.store.EnvCredential(provider, ""); ok {
		return []quotaTarget{{provider: provider, account: cred.DisplayLabel(0), cred: cred, hasCred: true}}
	}
	return []quotaTarget{{provider: provider}}
}

func (f *QuotaFetcher) primaryCredential(ctx context.Context, provider string) (Credential, bool) {
	if f.store == nil {
		return Credential{}, false
	}
	cred, err := f.store.Token(ctx, provider)
	if err != nil {
		return Credential{}, false
	}
	return cred, true
}

func (f *QuotaFetcher) envCredential(provider string) (Credential, bool) {
	if f.store == nil {
		return Credential{}, false
	}
	return f.store.EnvCredential(provider, "")
}

func (f *QuotaFetcher) cachedFresh(key string) (QuotaSnapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap, ok := f.cache[key]
	if !ok || f.now().Sub(snap.CachedAt) >= f.ttl {
		return QuotaSnapshot{}, false
	}
	return snap, true
}

func (f *QuotaFetcher) joinInflight(key string) (*quotaCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if existing, ok := f.inflight[key]; ok {
		return existing, false
	}
	call := &quotaCall{done: make(chan struct{})}
	f.inflight[key] = call
	return call, true
}

func (f *QuotaFetcher) finishInflight(key string, call *quotaCall, snap QuotaSnapshot) {
	f.mu.Lock()
	f.cache[key] = snap
	if f.inflight[key] == call {
		delete(f.inflight, key)
	}
	f.mu.Unlock()
	call.snap = snap
	close(call.done)
}

func waitQuotaCall(ctx context.Context, call *quotaCall, provider, account string, now time.Time) QuotaSnapshot {
	select {
	case <-call.done:
		return call.snap
	case <-ctx.Done():
		return unavailableSnapshot(provider, account, now)
	}
}

func (f *QuotaFetcher) fetchUncached(ctx context.Context, provider, account string, cred Credential) QuotaSnapshot {
	now := f.now()
	adapter, ok := quotaAdapterFor(provider)
	if !ok {
		return unavailableSnapshot(provider, account, now)
	}
	endpoint := cmp.Or(f.endpoints[provider], adapter.endpoint)
	if endpoint == "" {
		return unavailableSnapshot(provider, account, now)
	}
	reqCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	req, err := buildQuotaRequest(reqCtx, adapter, endpoint, cred)
	if err != nil {
		return unavailableSnapshot(provider, account, now)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return unavailableSnapshot(provider, account, now)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readBoundedBody(resp.Body, maxQuotaResponseBytes)
	if err != nil {
		return unavailableSnapshot(provider, account, now)
	}
	parsed, ok := adapter.parse(resp.StatusCode, resp.Header, body)
	if !ok {
		return unavailableSnapshot(provider, account, now)
	}
	return QuotaSnapshot{
		Provider:  provider,
		Account:   account,
		Status:    QuotaStatusOK,
		UsedPct:   clampPct(parsed.usedPct),
		Remaining: parsed.remaining,
		ResetsAt:  parsed.resetsAt,
		CachedAt:  now.UTC(),
	}
}

func buildQuotaRequest(ctx context.Context, adapter quotaAdapter, endpoint string, cred Credential) (*http.Request, error) {
	bodyBytes, err := adapterBody(adapter, cred)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if len(bodyBytes) > 0 {
		body = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, adapter.method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", quotaUserAgent)
	for k, v := range adapter.headers {
		req.Header.Set(k, v)
	}
	if err := applyQuotaAuth(req, adapter.authScheme, cred); err != nil {
		return nil, err
	}
	return req, nil
}

func adapterBody(adapter quotaAdapter, cred Credential) ([]byte, error) {
	if adapter.bodyBuilder != nil {
		return adapter.bodyBuilder(cred)
	}
	if adapter.body != "" {
		return []byte(adapter.body), nil
	}
	return nil, nil
}

var quotaAuthAppliers = map[string]func(*http.Request, Credential, string){
	"bearer": func(req *http.Request, _ Credential, secret string) {
		req.Header.Set("Authorization", "Bearer "+secret)
	},
	"token": func(req *http.Request, _ Credential, secret string) {
		req.Header.Set("Authorization", "token "+secret)
	},
	"x-api-key": func(req *http.Request, _ Credential, secret string) {
		req.Header.Set("x-api-key", secret)
	},
	"anthropic": func(req *http.Request, cred Credential, secret string) {
		if cred.Type == "oauth" && cred.Access != "" {
			req.Header.Set("Authorization", "Bearer "+cred.Access)
			return
		}
		req.Header.Set("x-api-key", secret)
	},
	"chatgpt": func(req *http.Request, cred Credential, secret string) {
		req.Header.Set("Authorization", "Bearer "+secret)
		if acct := cmp.Or(cred.AccountID, cred.Account); acct != "" {
			req.Header.Set("chatgpt-account-id", acct)
		}
	},
	"muse": func(req *http.Request, _ Credential, secret string) {
		req.Header.Set("Authorization", "Bearer "+secret)
	},
	"devin": func(*http.Request, Credential, string) {},
}

func applyQuotaAuth(req *http.Request, scheme string, cred Credential) error {
	secret := quotaSecretFor(scheme, cred)
	if secret == "" {
		return errors.New("missing credential")
	}
	if apply, ok := quotaAuthAppliers[scheme]; ok {
		apply(req, cred, secret)
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	return nil
}

func quotaSecretFor(scheme string, cred Credential) string {
	if scheme == "muse" {
		return cmp.Or(cred.Refresh, cred.Access, cred.Key)
	}
	return quotaSecretOf(cred)
}

func EnvAuthenticatedProviders() []string {
	var out []string
	for _, id := range Providers() {
		if oauthEnv, ok := providerOAuthEnvKeys[id]; ok && os.Getenv(oauthEnv) != "" {
			out = append(out, id)
			continue
		}
		if key := envKey(id, ""); key != "" && os.Getenv(key) != "" {
			out = append(out, id)
		}
	}
	return out
}

func quotaSecretOf(cred Credential) string {
	if cred.Type == "api_key" {
		return cred.Key
	}
	return cmp.Or(cred.Access, cred.Key)
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("quota response exceeds size limit")
	}
	return data, nil
}

func unavailableSnapshot(provider, account string, now time.Time) QuotaSnapshot {
	return QuotaSnapshot{
		Provider: provider,
		Account:  account,
		Status:   QuotaStatusUnavailable,
		CachedAt: now.UTC(),
	}
}

func quotaCacheKey(provider, identity string) string {
	return provider + "|" + identity
}

func clampPct(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Round(min(max(value, 0), 100)*10) / 10
}
