package auth_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestNegativeControl_OAuthOnlyBuiltinsDoNotSynthesizeAPIKeyEnv(t *testing.T) {
	t.Setenv("CHATGPT_API_KEY", "fake-chatgpt")
	t.Setenv("CURSOR_API_KEY", "fake-cursor")
	t.Setenv("ANTIGRAVITY_API_KEY", "fake-antigravity")
	t.Setenv("COPILOT_API_KEY", "fake-copilot")

	store := loadStore(t, t.TempDir())
	for _, provider := range []string{"chatgpt", "cursor", "antigravity", "copilot"} {
		if cred, ok := store.EnvCredential(provider, ""); ok {
			t.Errorf("%s synthesized env credential %+v, want none", provider, cred)
		}
	}
}

func TestNegativeControl_DevinInAPIKeyProviders(t *testing.T) {
	if !slices.Contains(auth.APIKeyProviders(), "devin") {
		t.Fatalf("APIKeyProviders() = %v, missing devin", auth.APIKeyProviders())
	}
}

func TestNegativeControl_XAIAPIKeyNeverHitsBillingProxy(t *testing.T) {
	assertAPIKeyNeverHitsRemote(t, "xai", "xai-api-secret", `{"used":10,"limit":100}`)
}

func TestNegativeControl_AnthropicAPIKeyNeverHitsOAuthUsage(t *testing.T) {
	assertAPIKeyNeverHitsRemote(t, "anthropic", "sk-ant-api03-secret", `{"five_hour":{"utilization":15}}`)
}

func assertAPIKeyNeverHitsRemote(t *testing.T, provider, key, body string) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, provider, auth.Credential{Type: "api_key", Key: key})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Endpoints: map[string]string{provider: srv.URL},
	})
	snap := fetcher.FetchProvider(t.Context(), provider, false)
	if hits.Load() != 0 {
		t.Fatalf("%s api_key hit remote quota endpoint %d times, want 0", provider, hits.Load())
	}
	if snap.Kind != auth.QuotaKindLocalOnly || snap.Status != auth.QuotaStatusLocalOnly {
		t.Fatalf("%s api_key snap = %+v, want localOnly", provider, snap)
	}
}

func TestNegativeControl_ZAISendsRawAuthorizationWithoutBearer(t *testing.T) {
	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":{"limits":[` +
			`{"type":"TIME_LIMIT","percentage":99,"unit":5,"number":1,"usageDetails":[{"modelCode":"search-prime"},{"modelCode":"web-reader"},{"modelCode":"zread"}]},` +
			`{"type":"CREDIT_LIMIT","currentValue":1438,"usage":12000,"percentage":11,"unit":3,"number":5,"nextResetTime":1796947200000}` +
			`]}}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "zai", auth.Credential{Type: "api_key", Key: "raw-zai-key"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Endpoints: map[string]string{"zai": srv.URL},
	})
	snap := fetcher.FetchProvider(t.Context(), "zai", false)
	if authHeader, _ := gotAuth.Load().(string); authHeader != "raw-zai-key" {
		t.Fatalf("zai Authorization = %q, want raw-zai-key without Bearer prefix", authHeader)
	}
	if snap.Status != auth.QuotaStatusOK || snap.UsedPct != 12.0 {
		t.Fatalf("zai snap = %+v, want ok with exact UsedPct=12.0 (1438/12000) ignoring zread", snap)
	}
}

func TestNegativeControl_MuseCodeIgnoresBogusUsedPct(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"is_subs_active":true,"used_pct":85}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "muse-code", auth.Credential{Type: "oauth", Refresh: "muse-tok"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Endpoints: map[string]string{"muse-code": srv.URL},
	})
	snap := fetcher.FetchProvider(t.Context(), "muse-code", false)
	if snap.Status != auth.QuotaStatusOK || !snap.HasUsedPct || snap.UsedPct != 0 {
		t.Fatalf("muse-code idle snap = %+v, want ok with idle UsedPct=0 ignoring bogus used_pct", snap)
	}
}

func TestNegativeControl_OpenAIAndQwenNeverPollRemote(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("x-ratelimit-remaining-requests", "90")
		w.Header().Set("x-ratelimit-limit-requests", "100")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "openai", auth.Credential{Type: "api_key", Key: "sk-openai"})
	mustAddStoreSlot(t, store, "qwen", auth.Credential{Type: "api_key", Key: "sk-qwen"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store: store,
		Endpoints: map[string]string{
			"openai": srv.URL + "/openai",
			"qwen":   srv.URL + "/qwen",
		},
	})
	_ = fetcher.FetchAll(t.Context(), []string{"openai", "qwen"}, false)
	if hits.Load() != 0 {
		t.Fatalf("openai/qwen made %d remote HTTP probes, want 0", hits.Load())
	}
}

func TestNegativeControl_MiniMaxRejectsNonZeroBaseRespStatusCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"base_resp":{"status_code":1004,"status_msg":"invalid key"},"model_remains":[{"model_name":"general","current_interval_usage_count":80,"current_interval_total_count":100,"current_interval_remaining_percent":80}]}`))
	}))
	defer srv.Close()

	store := loadStore(t, t.TempDir())
	mustAddStoreSlot(t, store, "minimax", auth.Credential{Type: "api_key", Key: "sk-mm"})
	fetcher := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Endpoints: map[string]string{"minimax": srv.URL},
	})
	snap := fetcher.FetchProvider(t.Context(), "minimax", false)
	if snap.Status != auth.QuotaStatusUnavailable {
		t.Fatalf("minimax nonzero base_resp snap = %+v, want unavailable", snap)
	}
}
