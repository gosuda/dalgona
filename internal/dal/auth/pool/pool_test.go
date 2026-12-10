package pool_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

func loadPoolStore(t *testing.T, home string) *auth.Store {
	t.Helper()
	store, err := auth.Load(home)
	if err != nil {
		t.Fatalf("load auth store: %v", err)
	}
	return store
}

func TestPoolABC401RefreshThenSiblingRotation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "tok-a-1", Refresh: "ref-a-1", Email: "alice@example.com", AccountID: "acct-a"})
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-backup-key"})

	var refreshCalls atomic.Int32
	p := pool.New(pool.Options{
		Store: store,
		Refresh: func(_ context.Context, _ oauth.Provider, refresh string) (oauth.Token, error) {
			refreshCalls.Add(1)
			if refresh != "ref-a-1" {
				t.Errorf("refresh token = %q, want ref-a-1", refresh)
			}
			return oauth.Token{Access: "tok-a-2", Refresh: "ref-a-2", Expires: time.Now().Add(time.Hour)}, nil
		},
	})

	leaseA := mustResolve(t, p, pool.ResolveRequest{SessionID: "s1", Provider: "anthropic"})
	if leaseA.Bearer != "tok-a-1" {
		t.Fatalf("initial Resolve = %+v", leaseA)
	}
	stepB := mustRecover(t, p, pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{SessionID: "s1", Provider: "anthropic"},
		Current:        leaseA,
		Status:         http.StatusUnauthorized,
		Err:            errors.New("anthropic: status 401"),
	})
	if stepB.Action != pool.ActionRefreshSame || stepB.Lease.Bearer != "tok-a-2" || refreshCalls.Load() != 1 {
		t.Fatalf("step (b) = %+v, refreshCalls=%d", stepB, refreshCalls.Load())
	}
	stepC := mustRecover(t, p, pool.RecoverRequest{
		ResolveRequest:   pool.ResolveRequest{SessionID: "s1", Provider: "anthropic"},
		Current:          stepB.Lease,
		Status:           http.StatusUnauthorized,
		Err:              errors.New("anthropic: status 401"),
		RefreshedCurrent: true,
	})
	if stepC.Action != pool.ActionRotateSlot || stepC.Lease.Bearer != "sk-ant-backup-key" || refreshCalls.Load() != 1 {
		t.Fatalf("step (c) = %+v, refreshCalls=%d", stepC, refreshCalls.Load())
	}
	checkNoSecrets(t, stepC.Notice, "sk-ant-backup-key", "tok-a-2")
}

func mustResolve(t *testing.T, p *pool.Pool, req pool.ResolveRequest) pool.Lease {
	t.Helper()
	lease, err := p.Resolve(t.Context(), req)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return lease
}

func mustRecover(t *testing.T, p *pool.Pool, req pool.RecoverRequest) pool.Recovery {
	t.Helper()
	rec, err := p.Recover(t.Context(), req)
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	return rec
}

func checkNoSecrets(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Fatalf("output leaked secret %q: %q", secret, text)
		}
	}
}

func TestPoolRotatesAcrossRateLimitQuotaAndExpiredAndSummarizesCleanly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "openai", auth.Credential{Type: "oauth", Access: "secret-a-99999", Refresh: "ref-a", Email: "a@example.com", AccountID: "a"})
	mustAddSlot(t, store, "openai", auth.Credential{Type: "oauth", Access: "secret-b-99999", Refresh: "ref-b", Email: "b@example.com", AccountID: "b"})
	mustAddSlot(t, store, "openai", auth.Credential{Type: "api_key", Key: "secret-c-99999"})

	clock := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	p := pool.New(pool.Options{
		Store: store,
		Now:   func() time.Time { return clock },
		Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
			t.Error("refresh must not run on direct rotation errors")
			return oauth.Token{}, errors.New("unexpected refresh")
		},
	})

	tried := map[string]bool{}
	lease1 := mustResolve(t, p, pool.ResolveRequest{SessionID: "s1", Provider: "openai", Tried: tried})
	if lease1.Label != "a@example.com" {
		t.Fatalf("slot 1 = %+v", lease1)
	}
	tried[lease1.SlotID] = true

	rec2 := mustRecover(t, p, pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{SessionID: "s1", Provider: "openai", Tried: tried},
		Current:        lease1,
		Status:         http.StatusTooManyRequests,
		Body:           []byte(`{"error":{"type":"rate_limit_error"}}`),
	})
	if rec2.Action != pool.ActionRotateSlot || rec2.Lease.Label != "b@example.com" {
		t.Fatalf("after 429 = %+v", rec2)
	}
	tried[rec2.Lease.SlotID] = true

	rec3 := mustRecover(t, p, pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{SessionID: "s1", Provider: "openai", Tried: tried},
		Current:        rec2.Lease,
		Status:         http.StatusPaymentRequired,
		Body:           []byte(`{"error":{"code":"insufficient_quota"}}`),
	})
	if rec3.Action != pool.ActionRotateSlot || rec3.Lease.Bearer != "secret-c-99999" {
		t.Fatalf("after 402 = %+v", rec3)
	}
	tried[rec3.Lease.SlotID] = true

	_, err := p.Recover(t.Context(), pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{SessionID: "s1", Provider: "openai", Tried: tried},
		Current:        rec3.Lease,
		Status:         http.StatusForbidden,
		Body:           []byte(`{"error":{"code":"subscription_expired"}}`),
	})
	if !errors.Is(err, pool.ErrExhausted) {
		t.Fatalf("expected ErrExhausted, got %v", err)
	}
	checkExhaustedSummary(t, err.Error())

	clock = clock.Add(time.Minute)
	healed := mustResolve(t, p, pool.ResolveRequest{SessionID: "s1", Provider: "openai"})
	if healed.Label != "a@example.com" {
		t.Fatalf("after cooldown expiry = %+v; want slot a restored", healed)
	}
}

func checkExhaustedSummary(t *testing.T, msg string) {
	t.Helper()
	for _, want := range []string{"rate-limited", "quota-exhausted", "expired", "a@example.com", "b@example.com"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("exhausted summary %q missing %q", msg, want)
		}
	}
	checkNoSecrets(t, msg, "secret-a-99999", "secret-b-99999", "secret-c-99999")
}

func TestPoolPostDeltaForbidsFallback(t *testing.T) {
	home := t.TempDir()
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "api_key", Key: "sk-11111111"})
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "api_key", Key: "sk-22222222"})
	p := pool.New(pool.Options{Store: store})
	lease, err := p.Resolve(t.Context(), pool.ResolveRequest{Provider: "anthropic"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Recover(t.Context(), pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{Provider: "anthropic"},
		Current:        lease,
		Status:         http.StatusTooManyRequests,
		EmittedDelta:   true,
	})
	if !errors.Is(err, pool.ErrPostDeltaNoFallback) {
		t.Fatalf("post-delta Recover error = %v, want ErrPostDeltaNoFallback", err)
	}
}

func TestPoolAdoptsExternalSlotAndReLoginHealsExpired(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CHATGPT_API_KEY", "")
	storeA := loadPoolStore(t, home)
	storeB := loadPoolStore(t, home)
	mustAddSlot(t, storeA, "chatgpt", auth.Credential{Type: "oauth", Access: "old-a-tok", Refresh: "ref-a", AccountID: "acct-a", Email: "a@example.com"})

	p := pool.New(pool.Options{Store: storeA})
	lease, err := p.Resolve(t.Context(), pool.ResolveRequest{Provider: "chatgpt"})
	if err != nil {
		t.Fatal(err)
	}

	mustAddSlot(t, storeB, "chatgpt", auth.Credential{Type: "oauth", Access: "fresh-b-tok", Refresh: "ref-b", AccountID: "acct-b", Email: "b@example.com"})
	rec, err := p.Recover(t.Context(), pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{Provider: "chatgpt"},
		Current:        lease,
		Status:         http.StatusForbidden,
		Body:           []byte(`{"error":{"code":"plan_expired"}}`),
	})
	if err != nil || rec.Lease.Label != "b@example.com" {
		t.Fatalf("Recover after external AddSlot = %+v, %v", rec, err)
	}

	mustAddSlot(t, storeB, "chatgpt", auth.Credential{Type: "oauth", Access: "relogged-a-tok", Refresh: "ref-a-2", AccountID: "acct-a", Email: "a@example.com"})
	summaries, err := p.Summaries(t.Context(), "chatgpt", "")
	if err != nil || len(summaries) != 2 || summaries[0].Status != pool.SlotReady {
		t.Fatalf("re-login did not clear SlotExpired: %+v, %v", summaries, err)
	}
}

func TestPoolConcurrentRefreshUnderLockRunsOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XAI_OAUTH_TOKEN", "")
	t.Setenv("XAI_API_KEY", "")
	storeA := loadPoolStore(t, home)
	storeB := loadPoolStore(t, home)
	mustAddSlot(t, storeA, "xai", auth.Credential{
		Type: "oauth", Access: "stale-xai", Refresh: "single-use-xai-1",
		Expires: "2020-01-01T00:00:00Z", AccountID: "xai-1",
	})

	var calls atomic.Int32
	refresh := func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return oauth.Token{Access: "fresh-xai", Refresh: "single-use-xai-2", Expires: time.Now().Add(time.Hour)}, nil
	}
	poolA := pool.New(pool.Options{Store: storeA, Refresh: refresh})
	poolB := pool.New(pool.Options{Store: storeB, Refresh: refresh})

	var wg sync.WaitGroup
	leases := make([]pool.Lease, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i, p := range []*pool.Pool{poolA, poolB} {
		wg.Go(func() {
			<-start
			leases[i], errs[i] = p.Resolve(t.Context(), pool.ResolveRequest{Provider: "xai"})
		})
	}
	close(start)
	wg.Wait()
	for i := range 2 {
		if errs[i] != nil || leases[i].Bearer != "fresh-xai" {
			t.Fatalf("worker %d lease = %+v, err = %v", i, leases[i], errs[i])
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent cross-store refresh calls = %d, want 1", calls.Load())
	}
}

func TestPoolReserveProtectsLeadQuotaFromSubagents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "low-quota-tok", AccountID: "low", Email: "low@example.com"})
	mustAddSlot(t, store, "anthropic", auth.Credential{Type: "oauth", Access: "high-quota-tok", AccountID: "high", Email: "high@example.com"})

	p := pool.New(pool.Options{
		Store:      store,
		ReservePct: 10,
		RemainingPct: func(_, slotID string) (int, bool) {
			if strings.Contains(slotID, "low") {
				return 8, true
			}
			return 65, true
		},
	})
	lead, err := p.Resolve(t.Context(), pool.ResolveRequest{Provider: "anthropic", Role: "lead"})
	if err != nil || lead.Label != "low@example.com" {
		t.Fatalf("lead role = %+v, %v; want low slot allowed for lead", lead, err)
	}
	sub, err := p.Resolve(t.Context(), pool.ResolveRequest{Provider: "anthropic", Role: "subagent"})
	if err != nil || sub.Label != "high@example.com" {
		t.Fatalf("subagent role = %+v, %v; want high slot when low <= 10%% reserve", sub, err)
	}
}

func TestClassifyFailureDistinguishesCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   pool.FailureKind
	}{
		{"401", 401, `{"error":"unauthorized"}`, pool.FailureAuthRefresh},
		{"403 revoked", 403, `{"error":{"message":"OAuth token has been revoked"}}`, pool.FailureAuthRefresh},
		{"403 policy", 403, `{"error":{"code":"oauth_not_allowed_for_organization"}}`, pool.FailureExpired},
		{"429 rate limit", 429, `{"error":{"type":"rate_limit_error"}}`, pool.FailureRateLimit},
		{"529 overloaded", 529, `{"error":{"type":"overloaded_error"}}`, pool.FailureRateLimit},
		{"429 quota", 429, `{"error":{"code":"usage_limit_reached"}}`, pool.FailureQuota},
		{"402 payment", 402, `{"error":"payment required"}`, pool.FailureQuota},
		{"billing_not_active", 400, `{"error":{"code":"billing_not_active"}}`, pool.FailureExpired},
		{"invalid_grant", 400, `{"error":"invalid_grant"}`, pool.FailureExpired},
		{"400 invalid input", 400, `{"error":{"code":"invalid_request"}}`, pool.FailureNone},
	}
	for _, tc := range cases {
		if got := pool.ClassifyFailure(tc.status, []byte(tc.body), nil); got != tc.want {
			t.Errorf("%s: ClassifyFailure = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func mustAddSlot(t *testing.T, store *auth.Store, provider string, c auth.Credential) {
	t.Helper()
	if err := store.AddSlot(provider, c); err != nil {
		t.Fatalf("AddSlot(%s): %v", provider, err)
	}
}

func TestPoolStepBRefreshTracksIdentityAfterExternalSlotRemoval(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	storeA := loadPoolStore(t, home)
	storeB := loadPoolStore(t, home)
	mustAddSlot(t, storeA, "anthropic", auth.Credential{Type: "oauth", Access: "tok-a-1", Refresh: "ref-a-1", AccountID: "acct-a", Email: "a@example.com"})
	mustAddSlot(t, storeA, "anthropic", auth.Credential{Type: "oauth", Access: "tok-b-1", Refresh: "ref-b-1", AccountID: "acct-b", Email: "b@example.com"})

	p := pool.New(pool.Options{
		Store: storeA,
		Refresh: func(_ context.Context, _ oauth.Provider, refresh string) (oauth.Token, error) {
			return oauth.Token{Access: "refreshed-" + refresh, Refresh: refresh, Expires: time.Now().Add(time.Hour)}, nil
		},
	})
	leaseA := mustResolve(t, p, pool.ResolveRequest{SessionID: "s1", Provider: "anthropic"})
	if err := storeB.RemoveSlot("anthropic", 0); err != nil {
		t.Fatalf("RemoveSlot(0): %v", err)
	}
	rec := mustRecover(t, p, pool.RecoverRequest{
		ResolveRequest: pool.ResolveRequest{SessionID: "s1", Provider: "anthropic"},
		Current:        leaseA,
		Status:         http.StatusUnauthorized,
		Err:            errors.New("401"),
	})
	if rec.Action != pool.ActionRotateSlot || rec.Lease.Label != "b@example.com" || rec.Lease.Bearer != "tok-b-1" {
		t.Fatalf("after removing slot A externally, expected rotation to B (never cross-account adopt), got %+v", rec)
	}
}
