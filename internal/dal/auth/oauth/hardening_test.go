package oauth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

func makeTestJWT(claimsJSON string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(claimsJSON))
	return header + "." + payload + ".sig"
}

func TestSourceRefreshPreservesIdentityMetadata(t *testing.T) {
	t.Parallel()
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":3600}`)
	}))
	defer server.Close()

	cached := oauth.Token{
		Access:  "stale-access",
		Refresh: "stale-refresh",
		Expires: time.Now().Add(-time.Minute),
		Account: "acct-123",
		Email:   "user@example.com",
		OrgID:   "org-456",
		OrgName: "Acme Corp",
	}
	var saved oauth.Token
	source := oauth.NewSource(
		oauth.Provider{ID: "test", TokenURL: server.URL},
		func(context.Context) (oauth.Token, error) { return cached, nil },
		func(_ context.Context, tok oauth.Token) error { saved = tok; return nil },
	)

	got, err := source.Token(t.Context())
	if err != nil {
		t.Fatalf("Source.Token: %v", err)
	}
	for _, tok := range []oauth.Token{got, saved} {
		if tok.Account != cached.Account || tok.Email != cached.Email || tok.OrgID != cached.OrgID || tok.OrgName != cached.OrgName {
			t.Fatalf("identity lost on refresh: got %+v, want account=%q email=%q orgID=%q orgName=%q",
				tok, cached.Account, cached.Email, cached.OrgID, cached.OrgName)
		}
	}
}

func TestChatGPTProviderUsesLocalhostRedirectAndLoopbackBind(t *testing.T) {
	t.Parallel()
	provider := mustProvider(t, "chatgpt")
	if provider.RedirectHost != "localhost" || provider.BindHost != "127.0.0.1" {
		t.Fatalf("chatgpt hosts = RedirectHost:%q BindHost:%q, want localhost / 127.0.0.1",
			provider.RedirectHost, provider.BindHost)
	}
}

func TestChatGPTRefreshUsesFormAndExtractsAccessJWTIdentity(t *testing.T) {
	t.Parallel()
	accessJWT := makeTestJWT(`{"https://api.openai.com/auth":{"chatgpt_account_id":"ws-acct-99"},"https://api.openai.com/profile":{"email":"Codex@Example.COM"}}`)
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
			http.Error(w, "expected form encoding, got "+ct, http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "parse form failed", http.StatusBadRequest)
			return
		}
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "rt-1" {
			http.Error(w, "unexpected refresh form", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"rt-2","expires_in":3600}`, accessJWT)
	}))
	defer server.Close()

	provider := mustProvider(t, "chatgpt")
	provider.TokenURL = server.URL
	tok, err := oauth.Refresh(t.Context(), provider, "rt-1")
	if err != nil {
		t.Fatalf("ChatGPT form refresh failed: %v", err)
	}
	if tok.Account != "ws-acct-99" || tok.Email != "codex@example.com" {
		t.Fatalf("ChatGPT access JWT identity = account:%q email:%q, want ws-acct-99 / codex@example.com",
			tok.Account, tok.Email)
	}
}

func TestChatGPTDevicePollEnforcesSafetyFloor(t *testing.T) {
	t.Parallel()
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/usercode":
			_, _ = io.WriteString(w, `{"device_auth_id":"da-1","user_code":"CODE-1","interval":"0"}`)
		case "/device-token":
			_, _ = io.WriteString(w, `{"authorization_code":"ac-1","code_verifier":"cv-1"}`)
		case "/oauth-token":
			_, _ = io.WriteString(w, `{"access_token":"cgpt-tok"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	provider := oauth.Provider{
		ID:                    "chatgpt",
		ClientID:              "client",
		DeviceURL:             server.URL + "/usercode",
		DeviceTokenURL:        server.URL + "/device-token",
		DeviceVerificationURL: "https://example.test/verify",
		DeviceRedirectURL:     "https://example.test/cb",
		TokenURL:              server.URL + "/oauth-token",
	}
	started := time.Now()
	tok, err := oauth.DeviceCode(t.Context(), provider, nil)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("ChatGPT device flow: %v", err)
	}
	if tok.Access != "cgpt-tok" {
		t.Fatalf("access = %q", tok.Access)
	}
	if elapsed < 7500*time.Millisecond {
		t.Fatalf("ChatGPT device poll elapsed %v, want >= 8s (5s floor + 3s safety)", elapsed)
	}
}

func TestAnthropicExtractsJSONAccountAndOrgIdentity(t *testing.T) {
	t.Parallel()
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"ant-access","refresh_token":"ant-refresh","expires_in":3600,"account":{"uuid":"acct-uuid-7","email_address":"Claude@Example.COM"},"organization":{"uuid":"org-uuid-9","name":"Anthropic Workspace"}}`)
	}))
	defer server.Close()

	provider := mustProvider(t, "anthropic")
	provider.TokenURL = server.URL
	provider.RedirectPort = freePort(t)
	tok, err := oauth.PKCE(
		t.Context(),
		provider,
		func(string) error { return nil },
		func(context.Context) (string, error) { return "claude-auth-code", nil },
	)
	if err != nil {
		t.Fatalf("Anthropic PKCE: %v", err)
	}
	if tok.Account != "acct-uuid-7" || tok.Email != "claude@example.com" || tok.OrgID != "org-uuid-9" || tok.OrgName != "Anthropic Workspace" {
		t.Fatalf("Anthropic identity = %+v", tok)
	}
}

func TestXAIDiscoveryCachesValidatedEndpoint(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		hits.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"token_endpoint":"https://auth.x.ai/oauth2/token"}`)),
		}, nil
	})}
	for range 2 {
		endpoint, err := oauth.DiscoverXAITokenEndpoint(t.Context(), client, "https://auth.x.ai")
		if err != nil || endpoint != "https://auth.x.ai/oauth2/token" {
			t.Fatalf("DiscoverXAITokenEndpoint = %q, %v", endpoint, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("xAI OIDC discovery HTTP calls = %d, want 1 (cached)", hits.Load())
	}
}

func TestXAIResolveFallsBackToTokenURLOnDiscoveryFailure(t *testing.T) {
	t.Parallel()
	failingClient := &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil
	})}
	issuer := "https://auth.x.ai"
	wantEndpoint := issuer + "/oauth2/token"
	provider := oauth.Provider{
		ID:        "xai",
		IssuerURL: issuer,
		TokenURL:  wantEndpoint,
	}
	endpoint, err := oauth.ResolveXAITokenEndpoint(t.Context(), failingClient, provider)
	if err != nil || endpoint != wantEndpoint {
		t.Fatalf("ResolveXAITokenEndpoint fallback = %q, %v; want TokenURL", endpoint, err)
	}
	badIssuer := oauth.Provider{
		ID:        "xai",
		IssuerURL: "https://evil.example",
		TokenURL:  wantEndpoint,
	}
	if _, badErr := oauth.ResolveXAITokenEndpoint(t.Context(), failingClient, badIssuer); badErr == nil {
		t.Fatal("ResolveXAITokenEndpoint accepted unpinned issuer")
	}
}

func TestXAIDevicePollEnforcesFiveSecondFloor(t *testing.T) {
	t.Parallel()
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/device":
			_, _ = io.WriteString(w, `{"device_code":"xd","user_code":"XU","verification_uri":"https://auth.x.ai/device","interval":1}`)
		case "/token":
			_, _ = io.WriteString(w, `{"access_token":"xai-access","refresh_token":"xai-ref","expires_in":3600}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	provider := oauth.Provider{
		ID:        "xai",
		ClientID:  "b1a00492-073a-47ea-816f-4c329264a828",
		DeviceURL: server.URL + "/device",
		TokenURL:  server.URL + "/token",
	}
	started := time.Now()
	tok, err := oauth.DeviceCode(t.Context(), provider, nil)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("xAI device flow: %v", err)
	}
	if tok.Access != "xai-access" {
		t.Fatalf("access = %q", tok.Access)
	}
	if elapsed < 4500*time.Millisecond {
		t.Fatalf("xAI device poll elapsed %v, want >= 5s RFC 8628 floor", elapsed)
	}
}

func TestDevinRefreshIsDisabled(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"should-not-happen"}`)
	}))
	defer server.Close()

	provider := mustProvider(t, "devin")
	provider.TokenURL = server.URL
	if _, err := oauth.Refresh(t.Context(), provider, "devin-session"); err == nil {
		t.Fatal("Devin Refresh succeeded, want refresh-none error")
	}
	if calls.Load() != 0 {
		t.Fatalf("Devin Refresh made %d HTTP calls, want 0", calls.Load())
	}
}

func TestCursorPublicIDIsCLI(t *testing.T) {
	t.Parallel()
	provider := mustProvider(t, "cursor")
	if provider.ClientID != "cli" {
		t.Fatalf("cursor ClientID = %q, want cli", provider.ClientID)
	}
}

func TestCursorRefreshRejectsDPoPSessionToken(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	provider := mustProvider(t, "cursor")
	provider.RefreshURL = srv.URL
	provider.KeyExchangeURL = srv.URL

	if _, err := oauth.Refresh(t.Context(), provider, "session_rt_dpop_bound"); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("session_rt_ refresh err = %v, want invalid_grant", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("session_rt_ hit network %d times, want 0", calls.Load())
	}
}

func TestCursorRefreshDashboardKeyAndFallbackExpiry(t *testing.T) {
	t.Parallel()
	var refreshCalls, exchangeCalls atomic.Int32
	refreshSrv := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		refreshCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"opaque-no-exp"}`)
	}))
	defer refreshSrv.Close()
	exchangeSrv := scopedServer(t, cursorDashboardExchangeHandler(&exchangeCalls))
	defer exchangeSrv.Close()

	provider := mustProvider(t, "cursor")
	provider.RefreshURL = refreshSrv.URL
	provider.KeyExchangeURL = exchangeSrv.URL

	before := time.Now()
	exchanged, err := oauth.Refresh(t.Context(), provider, "crsr_user_key_1")
	if err != nil {
		t.Fatalf("crsr_ refresh: %v", err)
	}
	if exchanged.Access != "exchanged-jwt" || exchanged.Refresh != "crsr_user_key_1" || exchangeCalls.Load() != 1 || refreshCalls.Load() != 0 {
		t.Fatalf("crsr_ result = %+v, exchange=%d refresh=%d", exchanged, exchangeCalls.Load(), refreshCalls.Load())
	}
	assertCursorFallbackExpiry(t, exchanged.Expires, before)

	sessionTok, err := oauth.Refresh(t.Context(), provider, "plain-refresh")
	if err != nil {
		t.Fatalf("plain cursor refresh: %v", err)
	}
	assertCursorFallbackExpiry(t, sessionTok.Expires, before)
}

func cursorDashboardExchangeHandler(calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer crsr_user_key_1" {
			http.Error(w, "missing crsr bearer", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.TrimSpace(string(body)) != "{}" {
			http.Error(w, "expected empty JSON object", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"accessToken":"exchanged-jwt"}`)
	}
}

func assertCursorFallbackExpiry(t *testing.T, expires, before time.Time) {
	t.Helper()
	if expires.Before(before.Add(54*time.Minute)) || expires.After(before.Add(56*time.Minute)) {
		t.Fatalf("cursor fallback expiry = %v, want ~55m from %v", expires, before)
	}
}

func TestCursorPollHardErrorsFailImmediately(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusGone} {
		t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
			t.Parallel()
			var polls atomic.Int32
			server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				polls.Add(1)
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"rejected"}`)
			}))
			defer server.Close()

			provider := oauth.Provider{ID: "cursor", AuthorizeURL: "https://example.test/login", PollURL: server.URL}
			if _, err := oauth.CursorPoll(t.Context(), provider, func(string) error { return nil }, nil); err == nil {
				t.Fatalf("HTTP %d succeeded, want immediate error", status)
			}
			if polls.Load() != 1 {
				t.Fatalf("HTTP %d polled %d times, want immediate fail on attempt 1", status, polls.Load())
			}
		})
	}
}

func TestCursorPollBacksOffOn429WithoutFailing(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if polls.Add(1) <= 4 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"accessToken":"cursor-after-429","refreshToken":"cursor-rt"}`)
	}))
	defer server.Close()

	provider := oauth.Provider{ID: "cursor", AuthorizeURL: "https://example.test/login", PollURL: server.URL}
	tok, err := oauth.CursorPoll(t.Context(), provider, func(string) error { return nil }, nil)
	if err != nil {
		t.Fatalf("CursorPoll after 429s failed: %v", err)
	}
	if tok.Access != "cursor-after-429" || polls.Load() != 5 {
		t.Fatalf("tok = %+v, polls = %d", tok, polls.Load())
	}
}

func TestOpenRouterPKCEFlowReturnsDurableAPIKey(t *testing.T) {
	t.Parallel()
	provider := mustProvider(t, "openrouter")
	assertOpenRouterDefaults(t, provider)

	var expectedChallenge atomic.Value
	tokenSrv := scopedServer(t, openRouterTokenHandler(t, &expectedChallenge))
	defer tokenSrv.Close()

	provider.TokenURL = tokenSrv.URL
	provider.RedirectPort = freePort(t)
	page := make(chan callbackPage, 1)
	tok, err := oauth.PKCE(t.Context(), provider, openRouterBrowserOpener(&expectedChallenge, page), nil)
	if err != nil {
		t.Fatalf("OpenRouter PKCE: %v", err)
	}
	if result := <-page; result.err != nil {
		t.Fatalf("OpenRouter callback: %v", result.err)
	}
	if tok.Access != "sk-or-v1-durable" || tok.Refresh != "" || !tok.Expires.IsZero() {
		t.Fatalf("OpenRouter token = %+v, want durable key with empty refresh and zero expiry", tok)
	}
	if _, refreshErr := oauth.Refresh(t.Context(), provider, "unused"); refreshErr == nil {
		t.Fatal("OpenRouter Refresh succeeded, want refresh-none error")
	}
}

func assertOpenRouterDefaults(t *testing.T, provider oauth.Provider) {
	t.Helper()
	if provider.AuthorizeURL != "https://openrouter.ai/auth" || provider.TokenURL != "https://openrouter.ai/api/v1/auth/keys" ||
		provider.RedirectPort != 54549 || provider.RedirectPath != "/callback" {
		t.Fatalf("openrouter provider = %+v", provider)
	}
}

func openRouterTokenHandler(t *testing.T, expectedChallenge *atomic.Value) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		fields := requestStringObject(t, r)
		if fields["code"] != "or-code-1" || fields["code_challenge_method"] != "S256" || fields["code_verifier"] == "" {
			t.Errorf("openrouter exchange fields = %v", fields)
		}
		if _, hasGrant := fields["grant_type"]; hasGrant {
			t.Errorf("openrouter exchange sent unexpected grant_type: %v", fields)
		}
		digest := sha256.Sum256([]byte(fields["code_verifier"]))
		if base64.RawURLEncoding.EncodeToString(digest[:]) != expectedChallenge.Load() {
			t.Errorf("openrouter verifier does not match S256 challenge")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"key":"sk-or-v1-durable"}`)
	}
}

func openRouterBrowserOpener(expectedChallenge *atomic.Value, page chan<- callbackPage) func(string) error {
	return func(rawURL string) error {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		q := parsed.Query()
		if q.Get("state") != "" {
			return errors.New("openrouter authorize URL must omit state")
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			return errors.New("openrouter authorize URL missing S256 challenge")
		}
		callbackURL := q.Get("callback_url")
		if callbackURL == "" {
			return errors.New("openrouter authorize URL missing callback_url")
		}
		expectedChallenge.Store(q.Get("code_challenge"))
		requestPage(callbackURL+"?code=or-code-1", page)
		return nil
	}
}

func TestKimiProviderHostSelectionAndDeviceFlow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	assertKimiHostSelection(t)

	jwtAccess := makeTestJWT(`{"user_id":"kimi-usr-42"}`)
	var seenDeviceID atomic.Value
	server := scopedServer(t, kimiServerHandler(t, jwtAccess, &seenDeviceID))
	defer server.Close()

	provider := mustProvider(t, "kimi")
	provider.DeviceURL = server.URL + "/api/oauth/device_authorization"
	provider.TokenURL = server.URL + "/api/oauth/token"

	tok, err := oauth.DeviceCode(t.Context(), provider, nil)
	if err != nil {
		t.Fatalf("kimi device flow: %v", err)
	}
	if tok.Access != jwtAccess || tok.Refresh != "kimi-rt-1" || tok.Account != "kimi-usr-42" {
		t.Fatalf("kimi token = %+v", tok)
	}
	persistedID := assertKimiPersistedDeviceID(t, home, seenDeviceID.Load())

	refreshed, err := oauth.Refresh(t.Context(), provider, tok.Refresh)
	if err != nil {
		t.Fatalf("kimi refresh: %v", err)
	}
	if refreshed.Access != jwtAccess || seenDeviceID.Load() != persistedID {
		t.Fatalf("kimi refreshed = %+v, device id = %v", refreshed, seenDeviceID.Load())
	}
}

func assertKimiHostSelection(t *testing.T) {
	t.Helper()
	t.Setenv("KIMI_OAUTH_HOST", "")
	globalProvider := mustProvider(t, "kimi")
	if globalProvider.ClientID != "17e5f671-d194-4dfb-9706-5516cb48c098" ||
		globalProvider.DeviceURL != "https://auth.kimi.ai/api/oauth/device_authorization" ||
		globalProvider.TokenURL != "https://auth.kimi.ai/api/oauth/token" {
		t.Fatalf("kimi global provider = %+v", globalProvider)
	}
	t.Setenv("KIMI_OAUTH_HOST", "https://auth.kimi.com/")
	chinaProvider := mustProvider(t, "kimi")
	if chinaProvider.DeviceURL != "https://auth.kimi.com/api/oauth/device_authorization" ||
		chinaProvider.TokenURL != "https://auth.kimi.com/api/oauth/token" {
		t.Fatalf("kimi china provider = %+v", chinaProvider)
	}
}

func kimiServerHandler(t *testing.T, jwtAccess string, seenDeviceID *atomic.Value) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assertKimiHeaders(t, r)
		seenDeviceID.Store(r.Header.Get("X-Msh-Device-Id"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/oauth/device_authorization":
			_, _ = io.WriteString(w, `{"device_code":"kd-1","user_code":"KIMI-1234","verification_uri":"https://auth.kimi.ai/verify","interval":1}`)
		case "/api/oauth/token":
			_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"kimi-rt-1","expires_in":3600}`, jwtAccess)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func assertKimiHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "KimiCLI/") {
		t.Errorf("%s User-Agent = %q, want KimiCLI/...", r.URL.Path, ua)
	}
	for _, hdr := range []string{"X-Msh-Platform", "X-Msh-Version", "X-Msh-Device-Name", "X-Msh-Device-Model", "X-Msh-Os-Version", "X-Msh-Device-Id"} {
		if strings.TrimSpace(r.Header.Get(hdr)) == "" {
			t.Errorf("%s missing header %s", r.URL.Path, hdr)
		}
	}
}

func assertKimiPersistedDeviceID(t *testing.T, home string, headerID any) string {
	t.Helper()
	deviceIDPath := filepath.Join(home, "kimi-device-id")
	info, statErr := os.Stat(deviceIDPath)
	if statErr != nil {
		t.Fatalf("stat kimi-device-id: %v", statErr)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("kimi-device-id mode = %o, want 0600", mode)
	}
	rawID, readErr := os.ReadFile(deviceIDPath)
	if readErr != nil {
		t.Fatalf("read kimi-device-id: %v", readErr)
	}
	persistedID := strings.TrimSpace(string(rawID))
	if persistedID == "" || persistedID != headerID {
		t.Fatalf("persisted device id = %q, header = %v", persistedID, headerID)
	}
	return persistedID
}
