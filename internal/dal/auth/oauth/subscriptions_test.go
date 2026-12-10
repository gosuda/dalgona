package oauth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

func TestSubscriptionProvidersByIDMatchDonors(t *testing.T) {
	checkMuseDonor(t)
	checkXAIDonor(t)
	checkZAIDonor(t)
}

func checkMuseDonor(t *testing.T) {
	t.Helper()
	muse := mustProvider(t, "muse-code")
	got := [5]string{muse.ClientID, muse.DeviceURL, muse.TokenURL, muse.KeyExchangeURL, muse.ExtraHeaders["x-api-version"]}
	want := [5]string{"1031625952748946", "https://auth.meta.com/oidc/device/authorization/", "https://auth.meta.com/oidc/device/token/", "https://api.meta.ai/muse-code/key", "1.0.0"}
	if got != want {
		t.Fatalf("muse-code = %q, want %q", got, want)
	}
	muse.ExtraHeaders["x-api-version"] = "mutated"
	if again := mustProvider(t, "muse-code"); again.ExtraHeaders["x-api-version"] != "1.0.0" {
		t.Fatalf("muse-code ExtraHeaders shared mutable state: %v", again.ExtraHeaders)
	}
}

func checkXAIDonor(t *testing.T) {
	t.Helper()
	xai := mustProvider(t, "xai")
	got := [3]string{xai.ClientID, xai.IssuerURL, xai.DeviceURL}
	want := [3]string{"b1a00492-073a-47ea-816f-4c329264a828", "https://auth.x.ai", "https://auth.x.ai/oauth2/device/code"}
	if got != want || len(xai.Scopes) != 6 {
		t.Fatalf("xai provider = %+v", xai)
	}
}

func checkZAIDonor(t *testing.T) {
	t.Helper()
	t.Setenv("ZAI_OAUTH_REDIRECT_URI", "https://custom.example/zai-cb")
	zai := mustProvider(t, "zai")
	got := [4]string{zai.ClientID, zai.AuthorizeURL, zai.TokenURL, zai.RedirectURI}
	want := [4]string{"client_P8X5CMWmlaRO9gyO-KSqtg", "https://chat.z.ai/api/oauth/authorize", "https://zcode.z.ai/api/v1/oauth/token", "https://custom.example/zai-cb"}
	if got != want || !zai.NoPKCE {
		t.Fatalf("zai provider = %+v", zai)
	}
}

func TestMuseCodeDeviceFlowMintsAndReusesKey(t *testing.T) {
	var mintCalls atomic.Int32
	server := scopedServer(t, museServerHandler(t, &mintCalls))
	defer server.Close()
	provider := oauth.Provider{
		ID:             "muse-code",
		ClientID:       "1031625952748946",
		DeviceURL:      server.URL + "/device",
		TokenURL:       server.URL + "/token",
		KeyExchangeURL: server.URL + "/muse-code/key",
		ExtraHeaders:   map[string]string{"x-api-version": "1.0.0"},
	}
	token, err := oauth.DeviceCode(context.Background(), provider, nil)
	if err != nil {
		t.Fatalf("muse-code device flow: %v", err)
	}
	want := oauth.Token{Access: "mk-live-123", Refresh: "meta-oauth-access", Account: "u-42", Email: "dev@example.com"}
	if token != want || mintCalls.Load() != 1 {
		t.Fatalf("muse-code token = %+v, mintCalls = %d; want %+v, 1", token, mintCalls.Load(), want)
	}
	reused, err := oauth.AttachMuseCodeKey(context.Background(), provider, token)
	if err != nil || reused != token || mintCalls.Load() != 1 {
		t.Fatalf("AttachMuseCodeKey reused = %+v, err = %v, mintCalls = %d", reused, err, mintCalls.Load())
	}
	if _, refreshErr := oauth.Refresh(context.Background(), provider, token.Refresh); refreshErr == nil || mintCalls.Load() != 1 {
		t.Fatalf("muse-code Refresh err = %v, mintCalls = %d; want error without minting", refreshErr, mintCalls.Load())
	}
}

func museServerHandler(t *testing.T, mintCalls *atomic.Int32) http.HandlerFunc {
	t.Helper()
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("x-api-version") != "1.0.0" {
			t.Errorf("path %s missing x-api-version 1.0.0: %q", request.URL.Path, request.Header.Get("x-api-version"))
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/device":
			if err := request.ParseForm(); err != nil || request.Form.Get("client_id") != "1031625952748946" || request.Form.Has("scope") {
				t.Errorf("muse device form = %v, err = %v", request.Form, err)
			}
			_, _ = io.WriteString(writer, `{"device_code":"d1","user_code":"ABCD-1234","verification_uri":"https://auth.meta.com/device","interval":0}`)
		case "/token":
			_, _ = io.WriteString(writer, `{"access_token":"meta-oauth-access"}`)
		case "/muse-code/key":
			handleMuseKeyRequest(t, writer, request, mintCalls)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}
}

func handleMuseKeyRequest(t *testing.T, writer http.ResponseWriter, request *http.Request, mintCalls *atomic.Int32) {
	t.Helper()
	mintCalls.Add(1)
	if request.Header.Get("Authorization") != "Bearer meta-oauth-access" {
		t.Errorf("muse key auth = %q", request.Header.Get("Authorization"))
	}
	body, _ := io.ReadAll(request.Body)
	if !bytes.Equal(bytes.TrimSpace(body), []byte(`{"onboard":true}`)) {
		t.Errorf("muse key body = %s, want onboard:true", body)
	}
	_, _ = io.WriteString(writer, `{"api_key":"mk-live-123","user_email":"DEV@Example.COM","user_id":"u-42","is_subs_active":true}`)
}

func TestMuseCodeInactiveSubscriptionFailsWithInvalidGrant(t *testing.T) {
	server := scopedServer(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"is_subs_active":false}`)
	}))
	defer server.Close()
	provider := oauth.Provider{ID: "muse-code", KeyExchangeURL: server.URL}
	_, err := oauth.ExchangeMuseCodeKey(context.Background(), provider, "tok", true)
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("inactive subscription error = %v, want invalid_grant", err)
	}
}

func TestXAIEndpointPinningAndDiscovery(t *testing.T) {
	goodAuth := []string{"https://auth.x.ai/oauth2/token", "https://x.ai/oauth2/token", "https://AUTH.X.AI/oauth2/token"}
	for _, raw := range goodAuth {
		if _, err := oauth.ValidateXAIEndpoint(raw, "token_endpoint"); err != nil {
			t.Fatalf("ValidateXAIEndpoint(%q) failed: %v", raw, err)
		}
	}
	badAuth := []string{"http://auth.x.ai/oauth2/token", "https://notx.ai/oauth2/token", "https://x.ai.evil.com/token", "https://user@auth.x.ai/token", "https://cli-chat-proxy.grok.com/v1/billing"}
	for _, raw := range badAuth {
		if _, err := oauth.ValidateXAIEndpoint(raw, "token_endpoint"); err == nil {
			t.Fatalf("ValidateXAIEndpoint(%q) unexpectedly succeeded", raw)
		}
	}
	billing, err := oauth.DefaultXAIBillingURL()
	if err != nil || billing != "https://cli-chat-proxy.grok.com/v1/billing?format=credits" {
		t.Fatalf("DefaultXAIBillingURL = %q, %v", billing, err)
	}
	if _, err := oauth.ValidateXAIBillingEndpoint("https://auth.x.ai/v1/billing", "billing_url"); err == nil {
		t.Fatal("ValidateXAIBillingEndpoint accepted non-grok host")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestXAIDiscoverTokenEndpointRejectsForeignHost(t *testing.T) {
	goodClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://auth.x.ai/.well-known/openid-configuration" {
			t.Errorf("discovery URL = %s", r.URL.String())
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token_endpoint":"https://auth.x.ai/oauth2/token"}`))}, nil
	})}
	endpoint, err := oauth.DiscoverXAITokenEndpoint(context.Background(), goodClient, "https://auth.x.ai")
	if err != nil || endpoint != "https://auth.x.ai/oauth2/token" {
		t.Fatalf("DiscoverXAITokenEndpoint = %q, %v", endpoint, err)
	}
	badClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token_endpoint":"https://evil.example/token"}`))}, nil
	})}
	if _, err := oauth.DiscoverXAITokenEndpoint(context.Background(), badClient, "https://auth.x.ai"); err == nil {
		t.Fatal("DiscoverXAITokenEndpoint accepted evil token_endpoint")
	}
}

func TestXAIDeviceFlowExtractsSubjectAndUserInfo(t *testing.T) {
	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"xai-sub-9"}`))
	jwtToken := "hdr." + jwtPayload + ".sig"
	server := scopedServer(t, xaiServerHandler(t, jwtToken))
	defer server.Close()
	provider := oauth.Provider{
		ID:          "xai",
		ClientID:    "b1a00492-073a-47ea-816f-4c329264a828",
		Scopes:      []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access"},
		DeviceURL:   server.URL + "/device",
		TokenURL:    server.URL + "/token",
		UserInfoURL: server.URL + "/userinfo",
	}
	token, err := oauth.DeviceCode(context.Background(), provider, nil)
	if err != nil {
		t.Fatalf("xai device flow: %v", err)
	}
	got := [4]string{token.Access, token.Refresh, token.Account, token.Email}
	want := [4]string{jwtToken, "xai-ref", "xai-sub-9", "grok@example.com"}
	if got != want {
		t.Fatalf("xai token = %q, want %q", got, want)
	}
}

func xaiServerHandler(t *testing.T, jwtToken string) http.HandlerFunc {
	t.Helper()
	return func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/device":
			_, _ = io.WriteString(writer, `{"device_code":"xd1","user_code":"GROK-1","verification_uri":"https://auth.x.ai/device","interval":0}`)
		case "/token":
			_, _ = io.WriteString(writer, `{"access_token":"`+jwtToken+`","refresh_token":"xai-ref","expires_in":3600}`)
		case "/userinfo":
			checkBearer(t, request, jwtToken)
			_, _ = io.WriteString(writer, `{"sub":"xai-sub-9","email":"Grok@Example.com"}`)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestZAIManualCodeExchangeMintsDalgonaKey(t *testing.T) {
	var createdKey atomic.Bool
	server := scopedServer(t, zaiServerHandler(t, &createdKey, false))
	defer server.Close()
	provider := oauth.Provider{
		ID:              "zai",
		ClientID:        "client_P8X5CMWmlaRO9gyO-KSqtg",
		AuthorizeURL:    "https://chat.z.ai/api/oauth/authorize",
		TokenURL:        server.URL + "/oauth/token",
		RedirectURI:     "zcode://zai-auth/callback",
		KeyExchangeURL:  server.URL + "/api/auth/z/login",
		BusinessBaseURL: server.URL,
		NoPKCE:          true,
	}
	var pasted string
	open := func(rawURL string) error {
		var err error
		pasted, err = captureZAIRedirect(rawURL)
		return err
	}
	token, err := oauth.PKCE(context.Background(), provider, open, func(context.Context) (string, error) {
		return pasted, nil
	})
	if err != nil {
		t.Fatalf("zai PKCE manual code: %v", err)
	}
	want := oauth.Token{Access: "kid-99.sec-88", Account: "usr-7", Email: "glm@example.com"}
	if !createdKey.Load() || token != want {
		t.Fatalf("zai token = %+v, created = %v; want %+v, true", token, createdKey.Load(), want)
	}
}

func captureZAIRedirect(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	if q.Get("code_challenge") != "" || q.Get("redirect_uri") != "zcode://zai-auth/callback" {
		return "", errors.New("unexpected zai authorize query: " + parsed.RawQuery)
	}
	return "zcode://zai-auth/callback?code=zai-code-1&state=" + url.QueryEscape(q.Get("state")), nil
}

func TestZAIReusesExistingDalgonaKey(t *testing.T) {
	var createdKey atomic.Bool
	server := scopedServer(t, zaiServerHandler(t, &createdKey, true))
	defer server.Close()
	provider := oauth.Provider{
		ID:              "zai",
		TokenURL:        server.URL + "/oauth/token",
		KeyExchangeURL:  server.URL + "/api/auth/z/login",
		BusinessBaseURL: server.URL,
	}
	token, err := oauth.ExchangeZAI(context.Background(), provider, "zai-code-1", "zcode://zai-auth/callback", "st-1")
	if err != nil {
		t.Fatalf("zai reuse exchange: %v", err)
	}
	if createdKey.Load() {
		t.Fatal("created a duplicate dalgona key instead of reusing the existing one")
	}
	if token.Access != "kid-existing.sec-88" {
		t.Fatalf("zai reused key = %q, want kid-existing.sec-88", token.Access)
	}
}

func zaiServerHandler(t *testing.T, created *atomic.Bool, hasExisting bool) http.HandlerFunc {
	t.Helper()
	return func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/oauth/token":
			handleZAICodeExchange(t, writer, request)
		case "/api/auth/z/login":
			handleZAIBizLogin(t, writer, request)
		case "/api/biz/customer/getCustomerInfo":
			checkBearer(t, request, "biz-tok-1")
			_, _ = io.WriteString(writer, `{"code":200,"data":{"organizations":[{"organizationId":"org-1","isDefault":false},{"organizationId":"org-2","isDefault":true,"projects":[{"projectId":"proj-9","isDefault":true}]}]}}`)
		case "/api/biz/v1/organization/org-2/projects/proj-9/api_keys":
			handleZAIKeysEndpoint(t, writer, request, created, hasExisting)
		case "/api/biz/v1/organization/org-2/projects/proj-9/api_keys/copy/kid-99",
			"/api/biz/v1/organization/org-2/projects/proj-9/api_keys/copy/kid-existing":
			checkBearer(t, request, "biz-tok-1")
			_, _ = io.WriteString(writer, `{"code":200,"data":{"secretKey":"sec-88"}}`)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}
}

func handleZAICodeExchange(t *testing.T, writer http.ResponseWriter, request *http.Request) {
	t.Helper()
	fields := requestStringObject(t, request)
	got := [3]string{fields["provider"], fields["code"], fields["redirect_uri"]}
	want := [3]string{"zai", "zai-code-1", "zcode://zai-auth/callback"}
	if got != want {
		t.Errorf("zai code exchange fields = %v", fields)
	}
	_, _ = io.WriteString(writer, `{"code":0,"data":{"zai":{"access_token":"zai-oauth-1"},"user":{"id":"usr-7","email":"GLM@Example.com"}}}`)
}

func handleZAIBizLogin(t *testing.T, writer http.ResponseWriter, request *http.Request) {
	t.Helper()
	fields := requestStringObject(t, request)
	if fields["token"] != "zai-oauth-1" {
		t.Errorf("zai biz login fields = %v", fields)
	}
	_, _ = io.WriteString(writer, `{"code":200,"success":true,"data":{"access_token":"biz-tok-1"}}`)
}

func handleZAIKeysEndpoint(t *testing.T, writer http.ResponseWriter, request *http.Request, created *atomic.Bool, hasExisting bool) {
	t.Helper()
	checkBearer(t, request, "biz-tok-1")
	if request.Method == http.MethodGet {
		if hasExisting {
			_, _ = io.WriteString(writer, `{"code":200,"data":{"list":[{"name":"other","apiKey":"kid-0"},{"name":"dalgona","apiKey":"kid-existing"}]}}`)
			return
		}
		_, _ = io.WriteString(writer, `{"code":200,"data":{"list":[{"name":"zcode-api-key","apiKey":"kid-0"}]}}`)
		return
	}
	created.Store(true)
	fields := requestStringObject(t, request)
	if fields["name"] != "dalgona" {
		t.Errorf("created key name = %q, want dalgona", fields["name"])
	}
	_, _ = io.WriteString(writer, `{"code":200,"data":{"apiKey":"kid-99"}}`)
}

func checkBearer(t *testing.T, request *http.Request, want string) {
	t.Helper()
	if request.Header.Get("Authorization") != "Bearer "+want {
		t.Errorf("%s auth = %q, want Bearer %s", request.URL.Path, request.Header.Get("Authorization"), want)
	}
}

func TestDevinSeatStatusIdentityUsesNonSpoofedMetadata(t *testing.T) {
	server := scopedServer(t, devinSeatStatusHandler(t))
	defer server.Close()
	identity, err := oauth.FetchDevinIdentity(context.Background(), nil, server.URL, "tok-devin")
	if err != nil {
		t.Fatalf("FetchDevinIdentity: %v", err)
	}
	want := oauth.DevinIdentity{Email: "eng@example.com", Account: "usr-devin-1", OrgID: "org-devin-9", OrgName: "Acme Org", PlanName: "Devin Pro"}
	if identity != want {
		t.Fatalf("devin identity = %+v, want %+v", identity, want)
	}
}

func devinSeatStatusHandler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Content-Type") != "application/proto" || request.Header.Get("Connect-Protocol-Version") != "1" {
			t.Errorf("devin headers = %v", request.Header)
		}
		body, _ := io.ReadAll(request.Body)
		if !bytes.Contains(body, []byte("dalgona")) || bytes.Contains(body, []byte("devin-cli")) || !bytes.Contains(body, []byte("devin-session-token$tok-devin")) {
			t.Errorf("devin metadata unexpected: %q", body)
		}
		writer.Header().Set("Content-Type", "application/proto")
		_, _ = writer.Write(buildDevinStatusResponse())
	}
}

func buildDevinStatusResponse() []byte {
	var userStatus []byte
	userStatus = protowire.AppendTag(userStatus, 5, protowire.BytesType)
	userStatus = protowire.AppendString(userStatus, "team-fallback")
	userStatus = protowire.AppendTag(userStatus, 7, protowire.BytesType)
	userStatus = protowire.AppendString(userStatus, "ENG@Example.com")
	userStatus = protowire.AppendTag(userStatus, 36, protowire.BytesType)
	userStatus = protowire.AppendString(userStatus, "usr-devin-1")

	var devinInfo []byte
	devinInfo = protowire.AppendTag(devinInfo, 4, protowire.BytesType)
	devinInfo = protowire.AppendString(devinInfo, "org-devin-9")
	devinInfo = protowire.AppendTag(devinInfo, 8, protowire.BytesType)
	devinInfo = protowire.AppendString(devinInfo, "Acme Org")

	var planInfo []byte
	planInfo = protowire.AppendTag(planInfo, 2, protowire.BytesType)
	planInfo = protowire.AppendString(planInfo, "Devin Pro")
	planInfo = protowire.AppendTag(planInfo, 33, protowire.BytesType)
	planInfo = protowire.AppendBytes(planInfo, devinInfo)

	var resp []byte
	resp = protowire.AppendTag(resp, 1, protowire.BytesType)
	resp = protowire.AppendBytes(resp, userStatus)
	resp = protowire.AppendTag(resp, 2, protowire.BytesType)
	resp = protowire.AppendBytes(resp, planInfo)
	return resp
}

func TestOAuthDeviceAndRefreshRejectRedirects(t *testing.T) {
	var leaked atomic.Bool
	server := scopedServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leaked" {
			leaked.Store(true)
			_, _ = io.WriteString(w, `{"access_token":"bad"}`)
			return
		}
		http.Redirect(w, r, "/leaked", http.StatusFound)
	}))
	defer server.Close()

	provider := oauth.Provider{
		ID:         "xai",
		ClientID:   "b1a00492-073a-47ea-816f-4c329264a828",
		DeviceURL:  server.URL + "/device",
		TokenURL:   server.URL + "/token",
		RefreshURL: server.URL + "/token",
	}
	if _, err := oauth.DeviceCode(context.Background(), provider, nil); err == nil || !strings.Contains(err.Error(), "redirect is not permitted") {
		t.Fatalf("DeviceCode redirect err = %v, want redirect rejection", err)
	}
	if _, err := oauth.Refresh(context.Background(), provider, "ref-1"); err == nil || !strings.Contains(err.Error(), "redirect is not permitted") {
		t.Fatalf("Refresh redirect err = %v, want redirect rejection", err)
	}
	if leaked.Load() {
		t.Fatal("OAuth request followed redirect to /leaked")
	}
}
