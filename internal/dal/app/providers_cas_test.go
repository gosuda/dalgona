package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLockedPoolEnsureFreshPersistsRefreshAndMetadata(t *testing.T) {
	clearProviderKeys(t)
	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fresh-tok","refresh_token":"fresh-ref","expires_in":3600}`)
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	store := loadStore(t, home)
	expired := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	seeded := auth.Credential{
		Type:      "oauth",
		Access:    "stale-tok",
		Refresh:   "stale-ref",
		Expires:   expired,
		Account:   "acct-1",
		AccountID: "acct-1",
		Email:     "user@example.com",
		OrgID:     "org-1",
		OrgName:   "Acme",
	}
	if err := store.SetCredential("chatgpt", seeded); err != nil {
		t.Fatal(err)
	}
	lookup := func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		if id == "chatgpt" && ok {
			p.TokenURL = srv.URL
		}
		return p, ok
	}
	creds := newCredentials(store, config.ProductDalgona, nil, lookup)
	defer creds.close()

	got, err := creds.ensureFreshPrimary(t.Context(), "chatgpt")
	if err != nil {
		t.Fatal(err)
	}
	assertRefreshedChatGPTCredential(t, got, refreshes.Load())
	second, err := creds.ensureFreshPrimary(t.Context(), "chatgpt")
	if err != nil || second.Access != "fresh-tok" || refreshes.Load() != 1 {
		t.Fatalf("second ensureFreshPrimary = %+v, err=%v, refreshes=%d (want reuse)", second, err, refreshes.Load())
	}
}

func assertRefreshedChatGPTCredential(t *testing.T, got auth.Credential, refreshes int32) {
	t.Helper()
	if got.Access != "fresh-tok" || got.Refresh != "fresh-ref" || refreshes != 1 {
		t.Fatalf("ensureFreshPrimary = %+v (refreshes=%d)", got, refreshes)
	}
	if got.Email != "user@example.com" || got.OrgID != "org-1" || got.OrgName != "Acme" {
		t.Fatalf("metadata dropped on refresh: %+v", got)
	}
}

func TestLockedPoolEnsureFreshAdoptsExternalRefresh(t *testing.T) {
	clearProviderKeys(t)
	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"unexpected","refresh_token":"r2","expires_in":3600}`)
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	expired := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if err := storeA.SetCredential("chatgpt", auth.Credential{
		Type: "oauth", Access: "stale", Refresh: "r1", Expires: expired, Account: "acct-1",
	}); err != nil {
		t.Fatal(err)
	}
	lookup := func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		if id == "chatgpt" && ok {
			p.TokenURL = srv.URL
		}
		return p, ok
	}
	creds := newCredentials(storeA, config.ProductDalgona, nil, lookup)
	defer creds.close()

	freshExp := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	if err := storeB.SetCredential("chatgpt", auth.Credential{
		Type: "oauth", Access: "ext-fresh", Refresh: "ext-ref", Expires: freshExp, Account: "acct-1",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := creds.ensureFreshPrimary(t.Context(), "chatgpt")
	if err != nil {
		t.Fatal(err)
	}
	if got.Access != "ext-fresh" || refreshes.Load() != 0 {
		t.Fatalf("got = %+v, refreshes=%d, want ext-fresh with 0 refreshes", got, refreshes.Load())
	}
}

func TestQuotaFetcherRefreshUsesLockedPoolEnsureFresh(t *testing.T) {
	clearProviderKeys(t)
	var refreshes atomic.Int32
	var seenQuotaAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			refreshes.Add(1)
			_, _ = io.WriteString(w, `{"access_token":"quota-fresh-tok","refresh_token":"ref-2","expires_in":3600}`)
			return
		}
		seenQuotaAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"rate_limit":{"primary_window":{"used_percent":25}}}`)
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	store := loadStore(t, home)
	expired := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if err := store.SetCredential("chatgpt", auth.Credential{
		Type: "oauth", Access: "quota-stale-tok", Refresh: "ref-1", Expires: expired, AccountID: "acct-q",
	}); err != nil {
		t.Fatal(err)
	}
	lookup := func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		if id == "chatgpt" && ok {
			p.TokenURL = srv.URL + "/token"
		}
		return p, ok
	}
	creds := newCredentials(store, config.ProductDalgona, nil, lookup)
	defer creds.close()
	creds.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Refresh:   creds.refreshQuotaCredential,
		Endpoints: map[string]string{"chatgpt": srv.URL + "/usage"},
	})
	snaps := creds.quotas.FetchAll(t.Context(), []string{"chatgpt"}, true)
	if len(snaps) != 1 || snaps[0].Status != auth.QuotaStatusOK || refreshes.Load() != 1 {
		t.Fatalf("snaps = %+v, refreshes=%d", snaps, refreshes.Load())
	}
	if seenQuotaAuth != "Bearer quota-fresh-tok" {
		t.Fatalf("quota request auth = %q, want Bearer quota-fresh-tok", seenQuotaAuth)
	}
}

func seedAnthropicCredential(t *testing.T, credential auth.Credential) *credentials {
	t.Helper()
	store := loadStore(t, t.TempDir())
	if err := store.SetCredential("anthropic", credential); err != nil {
		t.Fatal(err)
	}
	return newCredentials(store, config.ProductDal, nil)
}

func TestAnthropicOAuthCredentialFeedsTokenSource(t *testing.T) {
	clearProviderKeys(t)
	c := seedAnthropicCredential(t, auth.Credential{Type: "oauth", Access: "at", Refresh: "rt", Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	token, err := c.anthropicToken(t.Context())
	if err != nil || token != "at" {
		t.Fatalf("token = %q, %v", token, err)
	}
	key, err := (keyOverride{}).anthropicKey(c)(t.Context())
	if err != nil || key != "" {
		t.Fatalf("key = %q, %v", key, err)
	}
}

func TestAnthropicStoredKeyFeedsKeyPath(t *testing.T) {
	clearProviderKeys(t)
	c := seedAnthropicCredential(t, auth.Credential{Type: "api_key", Key: "sk-stored"})
	token, err := c.anthropicToken(t.Context())
	if err != nil || token != "" {
		t.Fatalf("token = %q, %v", token, err)
	}
	key, err := (keyOverride{}).anthropicKey(c)(t.Context())
	if err != nil || key != "sk-stored" {
		t.Fatalf("key = %q, %v", key, err)
	}
}

func TestAnthropicEnvKeyOverridesStore(t *testing.T) {
	clearProviderKeys(t)
	c := seedAnthropicCredential(t, auth.Credential{Type: "oauth", Access: "at", Refresh: "rt", Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	t.Setenv("ANTHROPIC_API_KEY", "sk-env")
	token, err := c.anthropicToken(t.Context())
	if err != nil || token != "" {
		t.Fatalf("token = %q, %v", token, err)
	}
	key, err := (keyOverride{}).anthropicKey(c)(t.Context())
	if err != nil || key != "sk-env" {
		t.Fatalf("key = %q, %v", key, err)
	}
}

func TestOverrideKeyDisablesAnthropicToken(t *testing.T) {
	t.Parallel()
	token := func(context.Context) (string, error) { return "at", nil }
	if got := (keyOverride{}).tokenFor("anthropic", token); got == nil {
		t.Fatal("token disabled without an override")
	}
	if got := (keyOverride{provider: "anthropic", key: "sk-candidate"}).tokenFor("anthropic", token); got != nil {
		t.Fatal("override key left the stored token enabled")
	}
	if got := (keyOverride{provider: "openai", key: "sk-candidate"}).tokenFor("anthropic", token); got == nil {
		t.Fatal("another provider override disabled the anthropic token")
	}
}
