package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestQuotaProvidersCoversAllTwentySevenAdapters(t *testing.T) {
	providers := auth.QuotaProviders()
	fixtures := allQuotaFixtures()
	if len(providers) != 27 || len(fixtures) != 25 {
		t.Fatalf("providers=%d fixtures=%d, want 27 providers and 25 remote fixtures", len(providers), len(fixtures))
	}

	var mu sync.Mutex
	seenHeaders := map[string]http.Header{}
	srv := newQuotaFixtureServer(t, fixtures, &mu, seenHeaders)
	store, endpoints := seedQuotaFixturesStore(t, providers, srv.URL)

	now := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Now:       func() time.Time { return now },
		Endpoints: endpoints,
	})
	snaps := fetcher.FetchAll(t.Context(), providers, false)
	assertAllQuotaSnapshotsOK(t, snaps, now, seenHeaders)
	if rem, ok := fetcher.CachedRemainingPct("anthropic", "anthropic:oauth:acct-anthropic||anthropic@example.com"); !ok || rem != 60 {
		t.Fatalf("CachedRemainingPct(anthropic) = (%d, %v), want (60, true)", rem, ok)
	}
}

func newQuotaFixtureServer(t *testing.T, fixtures map[string]quotaFixture, mu *sync.Mutex, seenHeaders map[string]http.Header) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		provider := strings.SplitN(path, "/", 2)[0]
		mu.Lock()
		seenHeaders[provider] = r.Header.Clone()
		mu.Unlock()
		if provider == "commandcode" {
			serveCommandCodeFixture(w, r)
			return
		}
		fx, ok := fixtures[provider]
		if !ok {
			http.NotFound(w, r)
			return
		}
		for k, v := range fx.headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fx.body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serveCommandCodeFixture(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/alpha/whoami"):
		_, _ = w.Write([]byte(`{"user":{"id":"u-1"},"org":{"id":"org-1"}}`))
	case strings.HasSuffix(r.URL.Path, "/alpha/billing/credits"):
		_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":50,"purchasedCredits":25,"freeCredits":0},"windowLimits":{"fiveHour":{"used":20,"cap":100,"resetAt":1796947200}}}`))
	default:
		http.NotFound(w, r)
	}
}

func seedQuotaFixturesStore(t *testing.T, providers []string, baseURL string) (*auth.Store, map[string]string) {
	t.Helper()
	clearBuiltinEnvKeys(t)
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	endpoints := make(map[string]string, len(providers))
	for _, id := range providers {
		endpoints[id] = baseURL + "/" + id
		cred := auth.Credential{Type: "api_key", Key: "test-key-" + id, Email: id + "@example.com", AccountID: "acct-" + id}
		if id == "chatgpt" || id == "anthropic" || id == "xai" {
			cred = auth.Credential{Type: "oauth", Access: "oauth-tok-" + id, AccountID: "acct-" + id, Email: id + "@example.com"}
		}
		if addErr := store.AddSlot(id, cred); addErr != nil {
			t.Fatalf("AddSlot(%s): %v", id, addErr)
		}
	}
	return store, endpoints
}

func assertAllQuotaSnapshotsOK(t *testing.T, snaps []auth.QuotaSnapshot, now time.Time, seenHeaders map[string]http.Header) {
	t.Helper()
	if len(snaps) != 27 {
		t.Fatalf("FetchAll returned %d snapshots, want 27", len(snaps))
	}
	for _, snap := range snaps {
		if snap.Provider == "openai" || snap.Provider == "qwen" {
			assertLocalOnlySnapshot(t, snap, now, seenHeaders)
			continue
		}
		assertRemoteSnapshotOK(t, snap, now, seenHeaders)
	}
}

func assertLocalOnlySnapshot(t *testing.T, snap auth.QuotaSnapshot, now time.Time, seenHeaders map[string]http.Header) {
	t.Helper()
	if snap.Kind != auth.QuotaKindLocalOnly || snap.Status != auth.QuotaStatusLocalOnly {
		t.Errorf("%s = (%q, %q), want localOnly", snap.Provider, snap.Kind, snap.Status)
	}
	if !snap.CachedAt.Equal(now) {
		t.Errorf("%s CachedAt = %v, want %v", snap.Provider, snap.CachedAt, now)
	}
	if _, hit := seenHeaders[snap.Provider]; hit {
		t.Errorf("%s made unexpected remote request", snap.Provider)
	}
}

func assertRemoteSnapshotOK(t *testing.T, snap auth.QuotaSnapshot, now time.Time, seenHeaders map[string]http.Header) {
	t.Helper()
	if snap.Status != auth.QuotaStatusOK {
		t.Errorf("provider %s status = %q, want %q", snap.Provider, snap.Status, auth.QuotaStatusOK)
	}
	if snap.Remaining == "" {
		t.Errorf("provider %s returned empty Remaining", snap.Provider)
	}
	if !snap.CachedAt.Equal(now) {
		t.Errorf("provider %s CachedAt = %v, want %v", snap.Provider, snap.CachedAt, now)
	}
	wantUA := "dalgona"
	if snap.Provider == "kimi" {
		wantUA = "KimiCLI/1.0"
	}
	if ua := seenHeaders[snap.Provider].Get("User-Agent"); ua != wantUA {
		t.Errorf("%s User-Agent = %q, want %q", snap.Provider, ua, wantUA)
	}
}

type quotaFixture struct {
	headers map[string]string
	body    []byte
}

func devinQuotaProtoFixture() []byte {
	var plan []byte
	plan = protowire.AppendTag(plan, 2, protowire.BytesType)
	plan = protowire.AppendString(plan, "Teams")
	plan = protowire.AppendTag(plan, 12, protowire.VarintType)
	plan = protowire.AppendVarint(plan, 500)
	var status []byte
	status = protowire.AppendTag(status, 6, protowire.VarintType)
	status = protowire.AppendVarint(status, 100)
	status = protowire.AppendTag(status, 8, protowire.VarintType)
	status = protowire.AppendVarint(status, 400)
	var user []byte
	user = protowire.AppendTag(user, 13, protowire.BytesType)
	user = protowire.AppendBytes(user, status)
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	out = protowire.AppendBytes(out, user)
	out = protowire.AppendTag(out, 2, protowire.BytesType)
	return protowire.AppendBytes(out, plan)
}

func allQuotaFixtures() map[string]quotaFixture {
	return map[string]quotaFixture{
		"anthropic":   {body: []byte(`{"five_hour":{"utilization":40,"resets_at":"2026-12-10T22:00:00Z"}}`)},
		"antigravity": {body: []byte(`{"buckets":[{"remainingFraction":0.75,"resetTime":"2026-12-11T00:00:00Z"}]}`)},
		"cerebras":    {headers: map[string]string{"x-ratelimit-remaining-requests-day": "800", "x-ratelimit-limit-requests-day": "1000"}},
		"chatgpt":     {body: []byte(`{"rate_limit":{"primary_window":{"used_percent":25,"reset_at":1796947200}}}`)},
		"chutes":      {body: []byte(`{"used":20,"quota":100}`)},
		"commandcode": {},
		"copilot":     {body: []byte(`{"quota_snapshots":{"premium_interactions":{"percent_remaining":85}},"quota_reset_date":"2027-01-01"}`)},
		"cursor":      {body: []byte(`{"gpt-4":{"numRequests":50,"maxRequestUsage":500},"startOfMonth":"2026-12-01T00:00:00Z"}`)},
		"deepseek":    {body: []byte(`{"balance_infos":[{"currency":"USD","total_balance":"12.50"}]}`)},
		"devin":       {body: devinQuotaProtoFixture()},
		"google":      {headers: map[string]string{"x-ratelimit-remaining-requests": "90", "x-ratelimit-limit-requests": "100"}},
		"groq":        {headers: map[string]string{"x-ratelimit-remaining-requests": "70", "x-ratelimit-limit-requests": "100", "x-ratelimit-reset-requests": "12s"}},
		"kimi":        {body: []byte(`{"usage":{"used":10,"limit":100,"resetTime":"2026-12-11T00:00:00Z"}}`)},
		"minimax":     {body: []byte(`{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_remaining_percent":80,"current_interval_status":1}]}`)},
		"mistral":     {headers: map[string]string{"x-ratelimit-remaining-tokens-month": "900000", "x-ratelimit-limit-tokens-month": "1000000"}},
		"moonshot":    {body: []byte(`{"data":{"available_balance":19.75}}`)},
		"muse-code":   {body: []byte(`{"is_subs_active":true,"subs_usage":{"window":{"used_percent":15,"window_duration_mins":300,"resets_at":"2026-12-11T00:00:00Z"}}}`)},
		"nanogpt":     {body: []byte(`{"daily":{"percentUsed":30,"resetAt":"2026-12-11T00:00:00Z"}}`)},
		"opencode-go": {body: []byte(`{"usage":{"rolling":{"status":"ok","percent":15,"resetsAt":"2026-12-10T22:00:00Z"},"weekly":{"status":"ok","percent":30,"resetsAt":"2026-12-17T00:00:00Z"},"monthly":{"status":"ok","percent":50,"resetsAt":"2027-01-01T00:00:00Z"}}}`)},
		"openrouter":  {body: []byte(`{"data":{"usage":2.5,"limit":10.0}}`)},
		"synthetic":   {body: []byte(`{"subscription":{"requests":45,"limit":100,"renewsAt":"2026-12-12T00:00:00Z"}}`)},
		"together":    {headers: map[string]string{"x-ratelimit-remaining": "180", "x-ratelimit-limit": "200"}},
		"venice":      {body: []byte(`{"data":{"balances":{"USD":42.0}}}`)},
		"xai":         {body: []byte(`{"config":{"currentPeriod":{"start":"2026-12-08T00:00:00Z","end":"2026-12-15T00:00:00Z","type":"WEEKLY"},"creditUsagePercent":30}}`)},
		"zai":         {body: []byte(`{"success":true,"data":{"limits":[{"type":"CREDIT_LIMIT","percentage":12,"unit":3,"number":5,"nextResetTime":1796947200000}]}}`)},
	}
}

func TestQuotaFetcherCachesForSixtySecondsAndDegradesUnavailable(t *testing.T) {
	var hits atomic.Int32
	srv := newQuotaDegradationServer(t, &hits)
	clock := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	fetcher := newQuotaDegradationFetcher(t, srv.URL, func() time.Time { return clock })

	start := time.Now()
	snaps := fetcher.FetchAll(t.Context(), []string{"openrouter", "deepseek", "xai", "zai", "kimi"}, false)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("FetchAll took %v, want fast concurrent timeout", elapsed)
	}
	assertQuotaDegradationSnapshots(t, snaps)
	assertQuotaCacheTTLBehavior(t, fetcher, &hits, &clock)
}

func newQuotaDegradationServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			hits.Add(1)
			_, _ = w.Write([]byte(`{"data":{"usage":2,"limit":10}}`))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		case "/badjson":
			_, _ = w.Write([]byte(`not-json`))
		case "/unauth":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newQuotaDegradationFetcher(t *testing.T, baseURL string, now func() time.Time) *auth.QuotaFetcher {
	t.Helper()
	clearBuiltinEnvKeys(t)
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"openrouter", "deepseek", "zai"} {
		_ = store.AddSlot(id, auth.Credential{Type: "api_key", Key: "k-" + id})
	}
	_ = store.AddSlot("xai", auth.Credential{Type: "oauth", Access: "oauth-xai"})
	return auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:    store,
		Now:      now,
		CacheTTL: 60 * time.Second,
		Timeout:  80 * time.Millisecond,
		Endpoints: map[string]string{
			"openrouter": baseURL + "/ok",
			"deepseek":   baseURL + "/slow",
			"xai":        baseURL + "/badjson",
			"zai":        baseURL + "/unauth",
		},
	})
}

func assertQuotaDegradationSnapshots(t *testing.T, snaps []auth.QuotaSnapshot) {
	t.Helper()
	byID := map[string]auth.QuotaSnapshot{}
	for _, snap := range snaps {
		byID[snap.Provider] = snap
	}
	if byID["openrouter"].Status != auth.QuotaStatusOK || byID["openrouter"].UsedPct != 20 {
		t.Fatalf("openrouter = %+v, want ok 20%%", byID["openrouter"])
	}
	for _, bad := range []string{"deepseek", "xai", "zai", "kimi"} {
		if byID[bad].Status != auth.QuotaStatusUnavailable || byID[bad].Kind != auth.QuotaKindUnavailable {
			t.Fatalf("%s status/kind = (%q, %q), want unavailable", bad, byID[bad].Status, byID[bad].Kind)
		}
	}
}

func assertQuotaCacheTTLBehavior(t *testing.T, fetcher *auth.QuotaFetcher, hits *atomic.Int32, clock *time.Time) {
	t.Helper()
	if hits.Load() != 1 {
		t.Fatalf("initial hits = %d, want 1", hits.Load())
	}
	*clock = clock.Add(30 * time.Second)
	_ = fetcher.FetchProvider(t.Context(), "openrouter", false)
	if hits.Load() != 1 {
		t.Fatalf("cached hits = %d, want 1", hits.Load())
	}
	_ = fetcher.FetchProvider(t.Context(), "openrouter", true)
	if hits.Load() != 2 {
		t.Fatalf("forced refresh hits = %d, want 2", hits.Load())
	}
	*clock = clock.Add(61 * time.Second)
	_ = fetcher.FetchProvider(context.Background(), "openrouter", false)
	if hits.Load() != 3 {
		t.Fatalf("post-TTL hits = %d, want 3", hits.Load())
	}
}

func TestQuotaFetcherMuseRefreshOnlyAndMultiSlotLabels(t *testing.T) {
	clearBuiltinEnvKeys(t)
	var museAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/muse":
			museAuth.Store(r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"is_subs_active":true,"subs_usage":{"window":{"used_percent":25,"window_duration_mins":300}}}`))
		case "/openrouter":
			_, _ = w.Write([]byte(`{"data":{"usage":1,"limit":10}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("muse-code", auth.Credential{Type: "oauth", Refresh: "muse-refresh-only"})
	_ = store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-slot-1"})
	_ = store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-slot-2"})

	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store: store,
		Endpoints: map[string]string{
			"muse-code":  srv.URL + "/muse",
			"openrouter": srv.URL + "/openrouter",
		},
	})
	snaps := fetcher.FetchAll(t.Context(), []string{"muse-code", "openrouter"}, false)
	assertMuseRefreshAndMultiSlotLabels(t, snaps, museAuth.Load())
}

func assertMuseRefreshAndMultiSlotLabels(t *testing.T, snaps []auth.QuotaSnapshot, rawAuth any) {
	t.Helper()
	if got, _ := rawAuth.(string); got != "Bearer muse-refresh-only" {
		t.Fatalf("muse Authorization = %q, want Bearer muse-refresh-only", got)
	}
	if len(snaps) != 3 {
		t.Fatalf("FetchAll returned %d snapshots (%+v), want 3", len(snaps), snaps)
	}
	if snaps[0].Provider != "muse-code" || snaps[0].Status != auth.QuotaStatusOK || snaps[0].UsedPct != 25 {
		t.Fatalf("muse-code snapshot = %+v, want ok 25%%", snaps[0])
	}
	if snaps[1].Account != "api-key-1" || snaps[2].Account != "api-key-2" {
		t.Fatalf("openrouter slot labels = [%q, %q], want [api-key-1, api-key-2]", snaps[1].Account, snaps[2].Account)
	}
}

var balanceOnlyPayloads = map[string]string{
	"/deepseek":   `{"balance_infos":[{"currency":"USD","total_balance":"0.00"}]}`,
	"/moonshot":   `{"data":{"available_balance":0}}`,
	"/openrouter": `{"data":{"limit_remaining":0}}`,
	"/venice":     `{"data":{"balances":{"USD":0}}}`,
}

func startBalanceOnlyQuotaServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := balanceOnlyPayloads[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
}

func TestQuotaFetcherBalanceOnlyDoesNotReport100PctRemaining(t *testing.T) {
	clearBuiltinEnvKeys(t)
	srv := startBalanceOnlyQuotaServer(t)
	defer srv.Close()

	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	endpoints := make(map[string]string)
	for _, provider := range []string{"deepseek", "moonshot", "openrouter", "venice"} {
		_ = store.AddSlot(provider, auth.Credential{Type: "api_key", Key: "k-" + provider})
		endpoints[provider] = srv.URL + "/" + provider
	}
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: endpoints})
	snaps := fetcher.FetchAll(t.Context(), []string{"deepseek", "moonshot", "openrouter", "venice"}, false)
	for _, snap := range snaps {
		if snap.Status != auth.QuotaStatusOK || snap.Kind != auth.QuotaKindBalance || snap.HasUsedPct || snap.Balance == nil {
			t.Fatalf("%s snap = %+v, want ok balance with HasUsedPct=false", snap.Provider, snap)
		}
		if rem, ok := fetcher.CachedRemainingPct(snap.Provider, ""); ok {
			t.Fatalf("CachedRemainingPct(%s) = (%d, true), want (0, false) for balance-only adapter", snap.Provider, rem)
		}
	}
}

func TestQuotaFetcherCanceledContextDoesNotCacheUnavailable(t *testing.T) {
	var mode atomic.Int32
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if mode.Load() == 0 {
			select {
			case started <- struct{}{}:
			default:
			}
			time.Sleep(300 * time.Millisecond)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"usage":1,"limit":10}}`))
	}))
	defer srv.Close()

	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-cancel"})
	clock := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Now:       func() time.Time { return clock },
		CacheTTL:  60 * time.Second,
		Timeout:   2 * time.Second,
		Endpoints: map[string]string{"openrouter": srv.URL},
	})

	reqCtx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()
	canceledSnap := fetcher.FetchProvider(reqCtx, "openrouter", false)
	if canceledSnap.Status != auth.QuotaStatusUnavailable {
		t.Fatalf("canceled snap = %+v, want unavailable", canceledSnap)
	}

	mode.Store(1)
	freshSnap := fetcher.FetchProvider(t.Context(), "openrouter", false)
	if freshSnap.Status != auth.QuotaStatusOK || freshSnap.UsedPct != 10 {
		t.Fatalf("post-cancel snap = %+v, want fresh ok 10%% instead of cached unavailable", freshSnap)
	}
}
