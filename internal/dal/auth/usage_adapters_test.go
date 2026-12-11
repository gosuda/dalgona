package auth_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestQuotaOptionsRefreshRefreshesExpiredOAuthBeforePoll(t *testing.T) {
	var seenAuth atomic.Value
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":35,"resets_at":"2026-12-10T22:00:00Z"}}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "anthropic", auth.Credential{
		Type: "oauth", Access: "expired-tok", Refresh: "ref-1",
		Expires: now.Add(-5 * time.Minute).Format(time.RFC3339),
	})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Now:       func() time.Time { return now },
		Endpoints: map[string]string{"anthropic": srv.URL},
		Refresh: func(_ context.Context, provider string, cred auth.Credential) (auth.Credential, error) {
			refreshCalls.Add(1)
			if provider != "anthropic" || cred.Access != "expired-tok" {
				return auth.Credential{}, errors.New("unexpected refresh input")
			}
			cred.Access = "refreshed-tok"
			cred.Expires = now.Add(time.Hour).Format(time.RFC3339)
			return cred, nil
		},
	})
	snap := fetcher.FetchProvider(t.Context(), "anthropic", false)
	if refreshCalls.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", refreshCalls.Load())
	}
	if got, _ := seenAuth.Load().(string); got != "Bearer refreshed-tok" {
		t.Fatalf("Authorization = %q, want Bearer refreshed-tok", got)
	}
	if snap.Kind != auth.QuotaKindWindows || snap.UsedPct != 35 {
		t.Fatalf("snap = %+v, want windows 35%%", snap)
	}
}

func TestQuotaOptionsRefreshFailureSkipsPoll(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "chatgpt", auth.Credential{
		Type: "oauth", Access: "expired-tok", Refresh: "ref-1",
		Expires: now.Add(-time.Minute).Format(time.RFC3339),
	})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Now:       func() time.Time { return now },
		Endpoints: map[string]string{"chatgpt": srv.URL},
		Refresh: func(context.Context, string, auth.Credential) (auth.Credential, error) {
			return auth.Credential{}, errors.New("refresh failed")
		},
	})
	snap := fetcher.FetchProvider(t.Context(), "chatgpt", false)
	if hits.Load() != 0 {
		t.Fatalf("http hits = %d, want 0 after failed refresh", hits.Load())
	}
	if snap.Kind != auth.QuotaKindUnavailable || snap.Status != auth.QuotaStatusUnavailable {
		t.Fatalf("snap = %+v, want unavailable", snap)
	}
}

func TestChatGPTQuotaParsesWindowsSpendControlAndCredits(t *testing.T) {
	var acctHeader atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acctHeader.Store(r.Header.Get("chatgpt-account-id"))
		_, _ = w.Write([]byte(`{
			"plan_type":"pro",
			"rate_limit":{
				"primary_window":{"used_percent":20,"limit_window_seconds":18000,"reset_at":1796947200},
				"secondary_window":{"used_percent":65,"limit_window_seconds":604800,"reset_at":1797552000}
			},
			"spend_control":{"reached":false,"individual_limit":{"used":12.5,"limit":50,"remaining":37.5,"reset_at":1797552000}},
			"credits":{"has_credits":true,"balance":"14.25"}
		}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "chatgpt", auth.Credential{Type: "oauth", Access: "cg-tok", AccountID: "acct-cg"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"chatgpt": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "chatgpt", false)
	if got, _ := acctHeader.Load().(string); got != "acct-cg" {
		t.Fatalf("chatgpt-account-id = %q, want acct-cg", got)
	}
	if snap.Kind != auth.QuotaKindWindows || snap.Plan != "pro" || len(snap.Windows) != 3 {
		t.Fatalf("chatgpt snap = %+v, want 3 windows and plan pro", snap)
	}
	if snap.Balance == nil || snap.Balance.Amount != 14.25 {
		t.Fatalf("chatgpt balance = %+v, want 14.25", snap.Balance)
	}
	if snap.UsedPct != 65 {
		t.Fatalf("chatgpt binding UsedPct = %v, want 65", snap.UsedPct)
	}
}

func TestXAIQuotaOAuthHeadersAndUnifiedBillingFallback(t *testing.T) {
	var seenTokenHeader atomic.Value
	var monthlyHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTokenHeader.Store(r.Header.Get("X-XAI-Token-Auth"))
		if r.URL.Query().Get("format") == "credits" {
			_, _ = w.Write([]byte(`{"config":{"isUnifiedBillingUser":true,"currentPeriod":{"start":"2026-12-08T00:00:00Z","end":"2026-12-15T00:00:00Z","type":"WEEKLY"}}}`))
			return
		}
		monthlyHits.Add(1)
		_, _ = w.Write([]byte(`{"config":{"billingPeriodStart":"2026-12-01T00:00:00Z","billingPeriodEnd":"2027-01-01T00:00:00Z","monthlyLimit":{"val":1000},"used":{"val":450}}}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "xai", auth.Credential{Type: "oauth", Access: "xai-jwt"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Now:       func() time.Time { return now },
		Endpoints: map[string]string{"xai": srv.URL + "/v1/billing?format=credits"},
	})
	snap := fetcher.FetchProvider(t.Context(), "xai", false)
	if hdr, _ := seenTokenHeader.Load().(string); hdr != "xai-grok-cli" {
		t.Fatalf("X-XAI-Token-Auth = %q, want xai-grok-cli", hdr)
	}
	if monthlyHits.Load() != 1 {
		t.Fatalf("monthly fallback hits = %d, want 1", monthlyHits.Load())
	}
	if snap.Kind != auth.QuotaKindWindows || snap.UsedPct != 45 || len(snap.Windows) != 1 || snap.Windows[0].ID != "1mo" {
		t.Fatalf("xai unified snap = %+v, want 1mo 45%%", snap)
	}
}

func TestAnthropicQuotaAcceptsSetupTokenAndParsesLimitsArray(t *testing.T) {
	var betaHeader atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		betaHeader.Store(r.Header.Get("anthropic-beta"))
		_, _ = w.Write([]byte(`{
			"five_hour":{"utilization":20,"resets_at":"2026-12-10T22:00:00Z"},
			"seven_day":{"utilization":55,"resets_at":"2026-12-17T00:00:00Z"},
			"limits":[{"kind":"weekly_scoped","percent":80,"resets_at":"2026-12-17T00:00:00Z","is_active":false,"scope":{"model":{"display_name":"Opus"}}}]
		}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-oat01-setup-secret"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"anthropic": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "anthropic", false)
	if hdr, _ := betaHeader.Load().(string); hdr != "oauth-2025-04-20" {
		t.Fatalf("anthropic-beta = %q, want oauth-2025-04-20", hdr)
	}
	if snap.Kind != auth.QuotaKindWindows || len(snap.Windows) != 3 || snap.UsedPct != 80 {
		t.Fatalf("anthropic snap = %+v, want 3 windows with binding 80%%", snap)
	}
}

func TestDevinQuotaParsesFullBucketsWindowsOverageAndTokenPrefix(t *testing.T) {
	var reqBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buildFullDevinStatusFixture())
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "devin", auth.Credential{Type: "api_key", Key: "sk-ws-legacy-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"devin": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "devin", false)
	assertDevinRequestMetadata(t, reqBody)
	assertDevinFullSnapshot(t, snap)
}

func assertDevinRequestMetadata(t *testing.T, reqBody []byte) {
	t.Helper()
	body := string(reqBody)
	if strings.Contains(body, "devin-session-token$sk-ws-") || !strings.Contains(body, "sk-ws-legacy-key") {
		t.Fatalf("legacy sk-ws- key was improperly prefixed in request body")
	}
	if !strings.Contains(body, "devin-cli") || !strings.Contains(body, "3000.12.57") {
		t.Fatalf("request metadata missing released CLI identity")
	}
}

func assertDevinFullSnapshot(t *testing.T, snap auth.QuotaSnapshot) {
	t.Helper()
	if snap.Kind != auth.QuotaKindWindows || snap.Plan != "Devin Pro" || len(snap.Windows) != 5 {
		t.Fatalf("devin snap = %+v, want 5 windows (daily, weekly, prompt, flow, flex)", snap)
	}
	if snap.Balance == nil || snap.Balance.Amount != 12.5 {
		t.Fatalf("devin overage balance = %+v, want $12.50", snap.Balance)
	}
	if snap.UsedPct != 60 {
		t.Fatalf("devin binding quota UsedPct = %v, want 60 (weekly 40%% remaining)", snap.UsedPct)
	}
}

func buildFullDevinStatusFixture() []byte {
	var plan []byte
	plan = protowire.AppendTag(plan, 2, protowire.BytesType)
	plan = protowire.AppendString(plan, "Devin Pro")
	plan = protowire.AppendTag(plan, 12, protowire.VarintType)
	plan = protowire.AppendVarint(plan, 500)
	plan = protowire.AppendTag(plan, 13, protowire.VarintType)
	plan = protowire.AppendVarint(plan, 1000)
	plan = protowire.AppendTag(plan, 14, protowire.VarintType)
	plan = protowire.AppendVarint(plan, 200)
	var ts []byte
	ts = protowire.AppendTag(ts, 1, protowire.VarintType)
	ts = protowire.AppendVarint(ts, 1798761600)
	var status []byte
	status = protowire.AppendTag(status, 3, protowire.BytesType)
	status = protowire.AppendBytes(status, ts)
	status = protowire.AppendTag(status, 4, protowire.VarintType)
	status = protowire.AppendVarint(status, 150)
	status = protowire.AppendTag(status, 5, protowire.VarintType)
	status = protowire.AppendVarint(status, 250)
	status = protowire.AppendTag(status, 6, protowire.VarintType)
	status = protowire.AppendVarint(status, 100)
	status = protowire.AppendTag(status, 7, protowire.VarintType)
	status = protowire.AppendVarint(status, 50)
	status = protowire.AppendTag(status, 8, protowire.VarintType)
	status = protowire.AppendVarint(status, 400)
	status = protowire.AppendTag(status, 9, protowire.VarintType)
	status = protowire.AppendVarint(status, 750)
	status = protowire.AppendTag(status, 14, protowire.VarintType)
	status = protowire.AppendVarint(status, 70)
	status = protowire.AppendTag(status, 15, protowire.VarintType)
	status = protowire.AppendVarint(status, 40)
	status = protowire.AppendTag(status, 16, protowire.VarintType)
	status = protowire.AppendVarint(status, 12500000)
	status = protowire.AppendTag(status, 17, protowire.VarintType)
	status = protowire.AppendVarint(status, 1797033600)
	status = protowire.AppendTag(status, 18, protowire.VarintType)
	status = protowire.AppendVarint(status, 1797552000)
	var user []byte
	user = protowire.AppendTag(user, 13, protowire.BytesType)
	user = protowire.AppendBytes(user, status)
	var out []byte
	out = protowire.AppendTag(out, 1, protowire.BytesType)
	out = protowire.AppendBytes(out, user)
	out = protowire.AppendTag(out, 2, protowire.BytesType)
	return protowire.AppendBytes(out, plan)
}

func TestMuseCodeSubsUsageAndInactiveRejection(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if mode.Load() == 0 {
			_, _ = w.Write([]byte(`{"is_subs_active":true,"subs_tier_name":"Pro","subs_usage":{"window":{"used_percent":18,"window_duration_mins":300,"resets_at":"2026-12-10T22:00:00Z"},"weekly":{"used_percent":42,"resets_at":"2026-12-14T00:00:00Z"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"is_subs_active":false}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "muse-code", auth.Credential{Type: "oauth", Refresh: "muse-tok"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"muse-code": srv.URL}})
	activeSnap := fetcher.FetchProvider(t.Context(), "muse-code", false)
	if activeSnap.Kind != auth.QuotaKindWindows || activeSnap.Plan != "Pro" || len(activeSnap.Windows) != 2 || activeSnap.UsedPct != 42 {
		t.Fatalf("active muse snap = %+v, want 2 windows binding 42%%", activeSnap)
	}
	mode.Store(1)
	inactiveSnap := fetcher.FetchProvider(t.Context(), "muse-code", true)
	if inactiveSnap.Kind != auth.QuotaKindUnavailable {
		t.Fatalf("inactive muse snap = %+v, want unavailable", inactiveSnap)
	}
}

func TestOpenCodeGoCommandCodeKimiAndMiniMaxAdapters(t *testing.T) {
	t.Run("opencode-go", assertOpenCodeGoAdapter)
	t.Run("commandcode-two-step", assertCommandCodeAdapter)
	t.Run("kimi-msh-headers", assertKimiAdapter)
	t.Run("minimax-skips-unavailable-bucket", assertMiniMaxAdapter)
}

func assertOpenCodeGoAdapter(t *testing.T) {
	var sessionHdr atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessionHdr.Store(r.Header.Get("x-opencode-session"))
		_, _ = w.Write([]byte(`{"usage":{"rolling":{"status":"ok","percent":25,"resetsAt":"2026-12-10T22:00:00Z"},"weekly":{"status":"ok","percent":40,"resetsAt":"2026-12-17T00:00:00Z"},"monthly":{"status":"rate-limited","percent":100,"resetsAt":"2027-01-01T00:00:00Z"}}}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "opencode-go", auth.Credential{Type: "api_key", Key: "oc-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"opencode-go": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "opencode-go", false)
	if hdr, _ := sessionHdr.Load().(string); hdr == "" {
		t.Fatal("missing x-opencode-session header")
	}
	if snap.Kind != auth.QuotaKindWindows || len(snap.Windows) != 3 || snap.UsedPct != 40 {
		t.Fatalf("opencode-go snap = %+v, want 3 windows with non-monthly binding 40%%", snap)
	}
}

func assertCommandCodeAdapter(t *testing.T) {
	var gotOrgQuery atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/alpha/whoami":
			_, _ = w.Write([]byte(`{"data":{"user":{"id":"u-42"},"org":{"id":"org-99"}}}`))
		case "/alpha/billing/credits":
			gotOrgQuery.Store(r.URL.Query().Get("orgId"))
			_, _ = w.Write([]byte(`{"data":{"credits":{"planId":"pro","monthlyCredits":100,"purchasedCredits":25,"freeCredits":5},"windowLimits":{"fiveHour":{"used":10,"cap":50,"resetAt":1796947200},"weekly":{"used":40,"cap":100,"resetAt":1797552000}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "commandcode", auth.Credential{Type: "api_key", Key: "cc-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"commandcode": srv.URL + "/provider"}})
	snap := fetcher.FetchProvider(t.Context(), "commandcode", false)
	if q, _ := gotOrgQuery.Load().(string); q != "org-99" {
		t.Fatalf("credits orgId query = %q, want org-99", q)
	}
	if snap.Kind != auth.QuotaKindWindows || len(snap.Windows) != 2 || snap.Balance == nil || snap.Balance.Amount != 130 {
		t.Fatalf("commandcode snap = %+v, want 2 windows and 130 credits balance", snap)
	}
}

func assertKimiAdapter(t *testing.T) {
	var platform, deviceID atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		platform.Store(r.Header.Get("X-Msh-Platform"))
		deviceID.Store(r.Header.Get("X-Msh-Device-Id"))
		_, _ = w.Write([]byte(`{"usage":{"used":20,"limit":100,"resetTime":"2026-12-17T00:00:00Z"},"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"used":3,"limit":10,"resetTime":"2026-12-10T22:00:00Z"}}]}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "kimi", auth.Credential{Type: "api_key", Key: "kimi-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"kimi": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "kimi", false)
	if p, _ := platform.Load().(string); p != "kimi_cli" {
		t.Fatalf("X-Msh-Platform = %q, want kimi_cli", p)
	}
	if d, _ := deviceID.Load().(string); d == "" {
		t.Fatal("X-Msh-Device-Id was empty")
	}
	if snap.Kind != auth.QuotaKindWindows || len(snap.Windows) != 2 || snap.Windows[0].ID != "5h" || snap.UsedPct != 30 {
		t.Fatalf("kimi snap = %+v, want 5h+7d windows with binding 30%%", snap)
	}
}

func assertMiniMaxAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"base_resp":{"status_code":0},"model_remains":[` +
			`{"model_name":"video","current_interval_total_count":0,"current_weekly_total_count":0,"current_interval_status":3,"current_weekly_status":3,"current_interval_remaining_percent":100,"current_weekly_remaining_percent":100},` +
			`{"model_name":"general","start_time":1796929200000,"end_time":1796947200000,"current_interval_remaining_percent":65,"current_interval_status":1,"current_weekly_remaining_percent":80,"current_weekly_status":1,"weekly_end_time":1797552000000}` +
			`]}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "minimax", auth.Credential{Type: "api_key", Key: "mm-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"minimax": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "minimax", false)
	if snap.Kind != auth.QuotaKindWindows || len(snap.Windows) != 2 || snap.Windows[0].ID != "5h" || snap.UsedPct != 35 {
		t.Fatalf("minimax snap = %+v, want 2 windows (5h 35%%, 7d 20%%) skipping unavailable video bucket", snap)
	}
}

func TestQuotaFetcherFetchAllMergesEnvBeforeStoredSlots(t *testing.T) {
	clearBuiltinEnvKeys(t)
	var seenBearer atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBearer.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"config":{"currentPeriod":{"start":"2026-12-08T00:00:00Z","end":"2026-12-15T00:00:00Z","type":"WEEKLY"},"creditUsagePercent":30}}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "xai", auth.Credential{Type: "api_key", Key: "stored-xai-api-key"})
	t.Setenv("XAI_OAUTH_TOKEN", "env-xai-oauth-tok")
	t.Setenv("XAI_API_KEY", "stored-xai-api-key")

	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Endpoints: map[string]string{"xai": srv.URL + "/v1/billing?format=credits"},
	})
	snaps := fetcher.FetchAll(t.Context(), nil, false)
	if len(snaps) != 2 {
		t.Fatalf("FetchAll returned %d snapshots (%+v), want 2 (env oauth + deduped api_key)", len(snaps), snaps)
	}
	if authHdr, _ := seenBearer.Load().(string); authHdr != "Bearer env-xai-oauth-tok" {
		t.Fatalf("xai Authorization = %q, want Bearer env-xai-oauth-tok", authHdr)
	}
	var gotWindows, gotLocal bool
	for _, snap := range snaps {
		if snap.Kind == auth.QuotaKindWindows && snap.UsedPct == 30 {
			gotWindows = true
		}
		if snap.Kind == auth.QuotaKindLocalOnly {
			gotLocal = true
		}
	}
	if !gotWindows || !gotLocal {
		t.Fatalf("snaps = %+v, want both env windows (30%%) and stored localOnly", snaps)
	}
}

func TestKimiQuotaDeviceIDHonorsStoreDir(t *testing.T) {
	t.Setenv("DALGONA_HOME", "")
	t.Setenv("DAL_HOME", "")
	storeDir := t.TempDir()
	const wantDeviceID = "store-scoped-kimi-device-id"
	if err := os.WriteFile(filepath.Join(storeDir, "kimi-device-id"), []byte(wantDeviceID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seenDeviceID atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenDeviceID.Store(r.Header.Get("X-Msh-Device-Id"))
		_, _ = w.Write([]byte(`{"usage":{"used":10,"limit":100,"resetTime":"2026-12-17T00:00:00Z"}}`))
	}))
	defer srv.Close()

	store := loadStore(t, storeDir)
	mustAddStoreSlot(t, store, "kimi", auth.Credential{Type: "api_key", Key: "kimi-store-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{Store: store, Endpoints: map[string]string{"kimi": srv.URL}})
	snap := fetcher.FetchProvider(t.Context(), "kimi", false)
	if snap.Kind != auth.QuotaKindWindows {
		t.Fatalf("kimi snap = %+v, want windows", snap)
	}
	if got, _ := seenDeviceID.Load().(string); got != wantDeviceID {
		t.Fatalf("X-Msh-Device-Id = %q, want %q from store dir", got, wantDeviceID)
	}
}
