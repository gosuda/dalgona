package auth

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type QuotaKind string

const (
	QuotaKindWindows     QuotaKind = "windows"
	QuotaKindBalance     QuotaKind = "balance"
	QuotaKindLocalOnly   QuotaKind = "localOnly"
	QuotaKindUnavailable QuotaKind = "unavailable"
)

const (
	QuotaStatusOK          = "ok"
	QuotaStatusLocalOnly   = "localOnly"
	QuotaStatusUnavailable = "unavailable"
	DefaultQuotaCacheTTL   = 60 * time.Second
	DefaultQuotaTimeout    = 3 * time.Second
	quotaRefreshLeadMargin = time.Minute
	maxQuotaResponseBytes  = 512 << 10
	quotaUserAgent         = "dalgona"
)

type QuotaWindow struct {
	ID         string
	Label      string
	UsedPct    float64
	HasUsedPct bool
	Used       float64
	Limit      float64
	Remaining  float64
	Unit       string
	ResetsAt   string
	Exhausted  bool
}

type QuotaBalance struct {
	Amount    float64
	Used      float64
	Limit     float64
	HasLimit  bool
	Currency  string
	Unit      string
	Formatted string
}

type QuotaSnapshot struct {
	Provider   string
	Account    string
	Kind       QuotaKind
	Status     string
	Plan       string
	Windows    []QuotaWindow
	Balance    *QuotaBalance
	UsedPct    float64
	HasUsedPct bool
	Remaining  string
	ResetsAt   string
	CachedAt   time.Time
}

type QuotaOptions struct {
	Store     *Store
	Client    *http.Client
	Now       func() time.Time
	CacheTTL  time.Duration
	Timeout   time.Duration
	Endpoints map[string]string
	Refresh   func(ctx context.Context, provider string, cred Credential) (Credential, error)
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
	refresh   func(ctx context.Context, provider string, cred Credential) (Credential, error)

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
		refresh:   opts.Refresh,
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
	f.finishInflight(key, call, snap, snap.Status != QuotaStatusUnavailable || ctx.Err() == nil)
	return snap
}

func (f *QuotaFetcher) CachedRemainingPct(provider, slotID string) (int, bool) {
	id := strings.ToLower(strings.TrimSpace(provider))
	identity := strings.TrimPrefix(slotID, id+":")
	if snap, ok := f.cachedFresh(quotaCacheKey(id, identity)); ok && snap.Status == QuotaStatusOK && snap.HasUsedPct {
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
		if strings.HasPrefix(key, prefix) && snap.Status == QuotaStatusOK && snap.HasUsedPct && now.Sub(snap.CachedAt) < f.ttl {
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
			if _, ok := quotaAdapters[id]; !ok {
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
		for idx, cred := range f.envCredentials(id) {
			targets = append(targets, quotaTarget{provider: id, account: cred.DisplayLabel(idx), cred: cred, hasCred: true})
		}
	}
	return targets
}

func (f *QuotaFetcher) targetsForOne(ctx context.Context, provider string) []quotaTarget {
	if f.store == nil {
		return []quotaTarget{{provider: provider}}
	}
	envCreds := f.store.EnvCredentials(provider, "")
	slots, err := f.store.StoredSlots(ctx, provider)
	if err != nil {
		slots = nil
	}
	merged := mergeUniqueCredentials(envCreds, slots)
	if len(merged) == 0 {
		return []quotaTarget{{provider: provider}}
	}
	return targetsFromCredentials(provider, merged)
}

func mergeUniqueCredentials(primary, secondary []Credential) []Credential {
	out := make([]Credential, 0, len(primary)+len(secondary))
	seen := make(map[string]struct{}, len(primary)+len(secondary))
	for _, list := range [][]Credential{primary, secondary} {
		for _, cred := range list {
			key := cred.IdentityKey()
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, cred)
		}
	}
	return out
}

func targetsFromCredentials(provider string, creds []Credential) []quotaTarget {
	out := make([]quotaTarget, 0, len(creds))
	for idx, cred := range creds {
		out = append(out, quotaTarget{provider: provider, account: cred.DisplayLabel(idx), cred: cred, hasCred: true})
	}
	return out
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

func (f *QuotaFetcher) envCredentials(provider string) []Credential {
	if f.store == nil {
		return nil
	}
	return f.store.EnvCredentials(provider, "")
}

func (f *QuotaFetcher) cachedFresh(key string) (QuotaSnapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap, ok := f.cache[key]
	if !ok || f.now().Sub(snap.CachedAt) >= f.ttl {
		return QuotaSnapshot{}, false
	}
	return cloneQuotaSnapshot(snap), true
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

func (f *QuotaFetcher) finishInflight(key string, call *quotaCall, snap QuotaSnapshot, cacheResult bool) {
	stored := cloneQuotaSnapshot(snap)
	f.mu.Lock()
	if cacheResult {
		f.cache[key] = stored
	}
	if f.inflight[key] == call {
		delete(f.inflight, key)
	}
	f.mu.Unlock()
	call.snap = stored
	close(call.done)
}

func waitQuotaCall(ctx context.Context, call *quotaCall, provider, account string, now time.Time) QuotaSnapshot {
	select {
	case <-call.done:
		return cloneQuotaSnapshot(call.snap)
	case <-ctx.Done():
		return unavailableSnapshot(provider, account, now)
	}
}

func cloneQuotaSnapshot(snap QuotaSnapshot) QuotaSnapshot {
	if len(snap.Windows) > 0 {
		snap.Windows = slices.Clone(snap.Windows)
	}
	if snap.Balance != nil {
		bal := *snap.Balance
		snap.Balance = &bal
	}
	return snap
}

func (f *QuotaFetcher) fetchUncached(ctx context.Context, provider, account string, cred Credential) QuotaSnapshot {
	now := f.now()
	adapter, ok := quotaAdapters[provider]
	if !ok {
		return unavailableSnapshot(provider, account, now)
	}
	if adapter.localOnly || (adapter.supports != nil && !adapter.supports(cred)) {
		return localOnlySnapshot(provider, account, now)
	}
	reqCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	refreshedCred, ready := f.prepareCredential(reqCtx, provider, cred, now)
	if !ready {
		return unavailableSnapshot(provider, account, now)
	}
	endpoint := f.resolveEndpoint(provider, adapter)
	if endpoint == "" {
		return unavailableSnapshot(provider, account, now)
	}
	parsed, ok := f.executeAdapter(reqCtx, adapter, endpoint, refreshedCred)
	if !ok {
		return unavailableSnapshot(provider, account, now)
	}
	return snapshotFromParsed(provider, account, parsed, now)
}

func (f *QuotaFetcher) prepareCredential(ctx context.Context, provider string, cred Credential, now time.Time) (Credential, bool) {
	if !needsQuotaRefresh(cred, now) {
		return cred, true
	}
	if f.refresh != nil {
		refreshed, err := f.refresh(ctx, provider, cred)
		if err != nil {
			return Credential{}, false
		}
		return refreshed, true
	}
	if isQuotaCredentialExpired(cred, now) {
		return Credential{}, false
	}
	return cred, true
}

func needsQuotaRefresh(cred Credential, now time.Time) bool {
	if cred.Type != "oauth" || cred.Expires == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, cred.Expires)
	if err != nil {
		return false
	}
	return expires.Sub(now) <= quotaRefreshLeadMargin
}

func isQuotaCredentialExpired(cred Credential, now time.Time) bool {
	if cred.Type != "oauth" || cred.Expires == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, cred.Expires)
	if err != nil {
		return false
	}
	return !expires.After(now)
}

func (f *QuotaFetcher) resolveEndpoint(provider string, adapter quotaAdapter) string {
	if explicit := f.endpoints[provider]; explicit != "" {
		return explicit
	}
	if adapter.resolveEndpoint != nil {
		if resolved := adapter.resolveEndpoint(); resolved != "" {
			return resolved
		}
	}
	return adapter.endpoint
}

type quotaHTTPResponse struct {
	status int
	header http.Header
	body   []byte
}

func (f *QuotaFetcher) executeAdapter(ctx context.Context, adapter quotaAdapter, endpoint string, cred Credential) (quotaParsed, bool) {
	if adapter.customFetch != nil {
		return adapter.customFetch(ctx, f, adapter, endpoint, cred)
	}
	resp, err := f.doQuotaRequest(ctx, adapter, endpoint, cred)
	if err != nil {
		return quotaParsed{}, false
	}
	return adapter.parse(resp.status, resp.header, resp.body)
}

func (f *QuotaFetcher) doQuotaRequest(ctx context.Context, adapter quotaAdapter, endpoint string, cred Credential) (quotaHTTPResponse, error) {
	req, err := f.buildQuotaRequest(ctx, adapter, endpoint, cred)
	if err != nil {
		return quotaHTTPResponse{}, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return quotaHTTPResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readBoundedBody(resp.Body, maxQuotaResponseBytes)
	if err != nil {
		return quotaHTTPResponse{}, err
	}
	return quotaHTTPResponse{status: resp.StatusCode, header: resp.Header, body: body}, nil
}

func (f *QuotaFetcher) storeDir() string {
	if f.store == nil {
		return ""
	}
	return f.store.Dir()
}

func snapshotFromParsed(provider, account string, parsed quotaParsed, now time.Time) QuotaSnapshot {
	kind := parsed.kind
	if kind == "" {
		kind = inferQuotaKind(parsed)
	}
	status := QuotaStatusOK
	switch kind {
	case QuotaKindWindows, QuotaKindBalance:
		status = QuotaStatusOK
	case QuotaKindLocalOnly:
		status = QuotaStatusLocalOnly
	case QuotaKindUnavailable:
		status = QuotaStatusUnavailable
	}
	return QuotaSnapshot{
		Provider:   provider,
		Account:    account,
		Kind:       kind,
		Status:     status,
		Plan:       parsed.plan,
		Windows:    slices.Clone(parsed.windows),
		Balance:    cloneBalance(parsed.balance),
		UsedPct:    clampPct(parsed.usedPct),
		HasUsedPct: parsed.hasUsedPct,
		Remaining:  parsed.remaining,
		ResetsAt:   parsed.resetsAt,
		CachedAt:   now.UTC(),
	}
}

func inferQuotaKind(parsed quotaParsed) QuotaKind {
	if len(parsed.windows) > 0 || parsed.hasUsedPct {
		return QuotaKindWindows
	}
	if parsed.balance != nil {
		return QuotaKindBalance
	}
	return QuotaKindUnavailable
}

func cloneBalance(bal *QuotaBalance) *QuotaBalance {
	if bal == nil {
		return nil
	}
	copied := *bal
	return &copied
}

func (f *QuotaFetcher) buildQuotaRequest(ctx context.Context, adapter quotaAdapter, endpoint string, cred Credential) (*http.Request, error) {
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
	if err := applyQuotaAuth(req, adapter.authScheme, cred, f.storeDir()); err != nil {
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

var quotaAuthAppliers = map[string]func(*http.Request, Credential, string, string){
	"raw": func(req *http.Request, _ Credential, secret, _ string) {
		req.Header.Set("Authorization", secret)
	},
	"token": func(req *http.Request, _ Credential, secret, _ string) {
		req.Header.Set("Authorization", "token "+secret)
	},
	"x-api-key": func(req *http.Request, _ Credential, secret, _ string) {
		req.Header.Set("x-api-key", secret)
	},
	"anthropic": func(req *http.Request, _ Credential, secret, _ string) {
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	},
	"xai_oauth": func(req *http.Request, _ Credential, secret, _ string) {
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	},
	"chatgpt": func(req *http.Request, cred Credential, secret, _ string) {
		req.Header.Set("Authorization", "Bearer "+secret)
		if acct := cmp.Or(cred.AccountID, cred.Account); acct != "" {
			req.Header.Set("chatgpt-account-id", acct)
		}
	},
	"kimi": func(req *http.Request, _ Credential, secret, storeDir string) {
		for k, v := range kimiQuotaHeaders(storeDir) {
			req.Header.Set(k, v)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
	},
	"devin": func(*http.Request, Credential, string, string) {},
}

func applyQuotaAuth(req *http.Request, scheme string, cred Credential, storeDir string) error {
	secret := quotaSecretFor(scheme, cred)
	if secret == "" {
		return errors.New("missing credential")
	}
	if apply, ok := quotaAuthAppliers[scheme]; ok {
		apply(req, cred, secret, storeDir)
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	return nil
}

func quotaSecretFor(scheme string, cred Credential) string {
	switch scheme {
	case "muse":
		return cmp.Or(cred.Refresh, cred.Access, cred.Key)
	case "xai_oauth":
		if cred.Type != "oauth" {
			return ""
		}
		return strings.TrimSpace(cred.Access)
	case "anthropic":
		return anthropicOAuthSecret(cred)
	default:
		return quotaSecretOf(cred)
	}
}

func anthropicOAuthSecret(cred Credential) string {
	if cred.Type == "oauth" && strings.TrimSpace(cred.Access) != "" {
		return strings.TrimSpace(cred.Access)
	}
	secret := strings.TrimSpace(quotaSecretOf(cred))
	if strings.HasPrefix(secret, "sk-ant-oat01-") {
		return secret
	}
	return ""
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

func localOnlySnapshot(provider, account string, now time.Time) QuotaSnapshot {
	return QuotaSnapshot{
		Provider: provider,
		Account:  account,
		Kind:     QuotaKindLocalOnly,
		Status:   QuotaStatusLocalOnly,
		CachedAt: now.UTC(),
	}
}

func unavailableSnapshot(provider, account string, now time.Time) QuotaSnapshot {
	return QuotaSnapshot{
		Provider: provider,
		Account:  account,
		Kind:     QuotaKindUnavailable,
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
