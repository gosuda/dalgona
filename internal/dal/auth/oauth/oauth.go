package oauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Provider struct {
	ID                    string
	AuthorizeURL          string
	TokenURL              string
	IssuerURL             string
	UserInfoURL           string
	KeyExchangeURL        string
	BusinessBaseURL       string
	SeatStatusURL         string
	ClientID              string
	ClientSecret          string
	Scopes                []string
	RedirectURI           string
	RedirectHost          string
	BindHost              string
	RedirectPort          int
	FallbackPort          int
	AllowPortFallback     bool
	RedirectPath          string
	NoPKCE                bool
	NoState               bool
	NoRefresh             bool
	DeviceURL             string
	DeviceTokenURL        string
	DeviceVerificationURL string
	DeviceRedirectURL     string
	PollURL               string
	RefreshURL            string
	ExtraAuthParams       map[string]string
	ExtraHeaders          map[string]string
	DevicePollParams      map[string]string
	Resource              string
}

func (p Provider) setResource(values url.Values) {
	if p.Resource != "" {
		values.Set("resource", p.Resource)
	}
}

type Token struct {
	Access  string
	Refresh string
	Expires time.Time
	Account string
	Email   string
	OrgID   string
	OrgName string
}

const (
	maxResponseBytes     = 1 << 20
	chatGPTPublicID      = "app_EMoamEEZ73f0CkXaXp7hrann"
	anthropicPublicID    = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	antigravityPublicID  = "1071006060591-tmhssin2h21lcre235vtdollojh4g403ep.apps.googleusercontent.com"
	antigravityPublicKey = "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"
	cursorPublicID       = "cli"
	copilotPublicID      = "Iv1.b507a08c87ecfe98"
	museCodePublicID     = "1031625952748946"
	xaiPublicID          = "b1a00492-073a-47ea-816f-4c329264a828"
	zaiPublicID          = "client_P8X5CMWmlaRO9gyO-KSqtg"
	kimiPublicID         = "17e5f671-d194-4dfb-9706-5516cb48c098"
	openAIEndpoint       = "https://auth.openai.com/oauth/token"
	claudeEndpoint       = "https://platform.claude.com/v1/oauth/token"
	googleEndpoint       = "https://oauth2.googleapis.com/token"
	devinEndpoint        = "https://api.devin.ai/auth/cli/token"
	devinSeatStatusURL   = "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus"
	openAIDeviceEndpoint = "https://auth.openai.com/api/accounts/deviceauth/token"
)

func ProviderByID(id string) (Provider, bool) {
	if provider, ok := primaryProviderByID(id); ok {
		return cloneProvider(provider), true
	}
	if provider, ok := subscriptionProviderByID(id); ok {
		return cloneProvider(provider), true
	}
	return Provider{}, false
}

func primaryProviderByID(id string) (Provider, bool) {
	switch id {
	case "chatgpt":
		return Provider{
			ID: "chatgpt", AuthorizeURL: "https://auth.openai.com/oauth/authorize", TokenURL: openAIEndpoint,
			ClientID: chatGPTPublicID, Scopes: []string{"openid", "profile", "email", "offline_access", "api.connectors.read", "api.connectors.invoke"},
			RedirectHost: "localhost", BindHost: "127.0.0.1", RedirectPort: 1455, FallbackPort: 1457, RedirectPath: "/auth/callback",
			DeviceURL: "https://auth.openai.com/api/accounts/deviceauth/usercode", DeviceTokenURL: openAIDeviceEndpoint,
			DeviceVerificationURL: "https://auth.openai.com/codex/device", DeviceRedirectURL: "https://auth.openai.com/deviceauth/callback",
			ExtraAuthParams: map[string]string{"id_token_add_organizations": "true", "codex_cli_simplified_flow": "true", "originator": "codex_cli_rs"},
		}, true
	case "anthropic":
		return Provider{
			ID: "anthropic", AuthorizeURL: "https://claude.ai/oauth/authorize", TokenURL: claudeEndpoint,
			ClientID: anthropicPublicID, Scopes: []string{"org:create_api_key", "user:profile", "user:inference", "user:sessions:claude_code", "user:mcp_servers", "user:file_upload"},
			RedirectHost: "localhost", BindHost: "127.0.0.1", RedirectPort: 53692, AllowPortFallback: true, RedirectPath: "/callback",
			ExtraAuthParams: map[string]string{"code": "true"},
		}, true
	case "antigravity":
		return Provider{
			ID: "antigravity", AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: googleEndpoint,
			ClientID: antigravityPublicID, ClientSecret: antigravityPublicKey,
			Scopes:       []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile", "https://www.googleapis.com/auth/cclog", "https://www.googleapis.com/auth/experimentsandconfigs", "https://www.googleapis.com/auth/aicode"},
			RedirectHost: "127.0.0.1", RedirectPort: 51121, RedirectPath: "/oauth-callback",
			ExtraAuthParams: map[string]string{"access_type": "offline", "prompt": "consent"},
		}, true
	case "devin":
		return Provider{
			ID: "devin", AuthorizeURL: "https://app.devin.ai/auth/cli/continue", TokenURL: devinEndpoint,
			SeatStatusURL: devinSeatStatusURL, RedirectHost: "127.0.0.1", RedirectPort: 59653, RedirectPath: "/callback",
			NoRefresh: true, ExtraAuthParams: map[string]string{"prompt": "select_account"},
		}, true
	case "cursor":
		return Provider{
			ID: "cursor", AuthorizeURL: "https://cursor.com/loginDeepControl", ClientID: cursorPublicID,
			PollURL: "https://api2.cursor.sh/auth/poll", RefreshURL: cursorRefreshEndpoint,
			KeyExchangeURL: cursorKeyExchangeURL, ExtraAuthParams: map[string]string{},
		}, true
	default:
		return Provider{}, false
	}
}

func subscriptionProviderByID(id string) (Provider, bool) {
	switch id {
	case "copilot":
		return Provider{ //nolint:gosec // G101: public OAuth client ID published by GitHub for Copilot CLI
			ID: "copilot", ClientID: copilotPublicID, Scopes: []string{"read:user"},
			DeviceURL: "https://github.com/login/device/code", DeviceVerificationURL: "https://github.com/login/device",
			TokenURL: "https://github.com/login/oauth/access_token",
		}, true
	case "muse-code":
		return Provider{ //nolint:gosec // G101: public OAuth client ID and device endpoints for Meta Muse Code
			ID: "muse-code", ClientID: museCodePublicID,
			DeviceURL: "https://auth.meta.com/oidc/device/authorization/", TokenURL: "https://auth.meta.com/oidc/device/token/",
			KeyExchangeURL: "https://api.meta.ai/muse-code/key", ExtraHeaders: map[string]string{"x-api-version": "1.0.0"},
			NoRefresh: true,
		}, true
	case "xai":
		return Provider{ //nolint:gosec // G101: public OAuth client ID and OIDC endpoints for xAI Grok
			ID: "xai", ClientID: xaiPublicID,
			Scopes:    []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access"},
			IssuerURL: "https://auth.x.ai", DeviceURL: "https://auth.x.ai/oauth2/device/code",
			TokenURL: "https://auth.x.ai/oauth2/token", UserInfoURL: "https://auth.x.ai/oauth2/userinfo",
		}, true
	case "zai":
		return Provider{
			ID: "zai", ClientID: cmp.Or(os.Getenv("ZAI_OAUTH_CLIENT_ID"), zaiPublicID),
			AuthorizeURL:    cmp.Or(os.Getenv("ZAI_OAUTH_AUTHORIZE_URL"), "https://chat.z.ai/api/oauth/authorize"),
			TokenURL:        cmp.Or(os.Getenv("ZAI_OAUTH_TOKEN_URL"), "https://zcode.z.ai/api/v1/oauth/token"),
			RedirectURI:     cmp.Or(os.Getenv("ZAI_OAUTH_REDIRECT_URI"), "zcode://zai-auth/callback"),
			KeyExchangeURL:  cmp.Or(os.Getenv("ZAI_BUSINESS_LOGIN_URL"), "https://api.z.ai/api/auth/z/login"),
			BusinessBaseURL: cmp.Or(os.Getenv("ZAI_BIZ_BASE"), "https://api.z.ai"),
			NoPKCE:          true, NoRefresh: true,
		}, true
	case "openrouter":
		return openRouterProvider(), true
	case "kimi":
		return kimiProvider(), true
	default:
		return Provider{}, false
	}
}

func cloneProvider(provider Provider) Provider {
	if provider.Scopes != nil {
		provider.Scopes = slices.Clone(provider.Scopes)
	}
	if provider.ExtraAuthParams != nil {
		provider.ExtraAuthParams = maps.Clone(provider.ExtraAuthParams)
	}
	if provider.ExtraHeaders != nil {
		provider.ExtraHeaders = maps.Clone(provider.ExtraHeaders)
	}
	if provider.DevicePollParams != nil {
		provider.DevicePollParams = maps.Clone(provider.DevicePollParams)
	}
	return provider
}

const callbackDrain = 5 * time.Second

type callbackServer struct {
	server   *http.Server
	served   chan struct{}
	redirect string
	result   chan callbackResult
}

type callbackResult struct {
	code  string
	state string
}

type authorization struct {
	code   string
	state  string
	pasted bool
	err    error
}

type pkceParameters struct {
	verifier  string
	challenge string
	state     string
}

func startCallback(provider Provider, expectedState string) (*callbackServer, error) {
	host := cmp.Or(provider.BindHost, provider.RedirectHost)
	if host == "" {
		return nil, errors.New("provider has no callback")
	}
	listener, err := listenCallback(provider, host)
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirect := "http://" + net.JoinHostPort(provider.RedirectHost, strconv.Itoa(port)) + provider.RedirectPath
	result := make(chan callbackResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(provider.RedirectPath, func(writer http.ResponseWriter, request *http.Request) {
		query := request.URL.Query()
		code := query.Get("code")
		state := query.Get("state")
		if code == "" || (!provider.NoState && subtle.ConstantTimeCompare([]byte(state), []byte(expectedState)) != 1) {
			http.Error(writer, "invalid oauth callback", http.StatusBadRequest)
			return
		}
		select {
		case result <- callbackResult{code: code, state: state}:
		default:
		}
		writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(writer, "Login complete. You can close this tab.")
	})
	server := &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	return &callbackServer{server: server, served: served, redirect: redirect, result: result}, nil
}

func listenCallback(provider Provider, host string) (net.Listener, error) {
	ports := []int{provider.RedirectPort}
	if provider.FallbackPort > 0 || provider.AllowPortFallback {
		ports = append(ports, provider.FallbackPort)
	}
	listenErrors := make([]error, 0, len(ports))
	for _, port := range ports {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			return listener, nil
		}
		listenErrors = append(listenErrors, err)
	}
	return nil, fmt.Errorf("oauth callback listen: %w", errors.Join(listenErrors...))
}

func (callback *callbackServer) Close(ctx context.Context) error {
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), callbackDrain)
	defer cancel()
	err := callback.server.Shutdown(drain)
	if err != nil {
		err = errors.Join(err, callback.server.Close())
	}
	<-callback.served
	if err != nil {
		return fmt.Errorf("close oauth callback: %w", err)
	}
	return nil
}

func PKCE(ctx context.Context, provider Provider, open func(string) error, paste func(context.Context) (string, error)) (Token, error) {
	flowContext, cancel := context.WithCancel(ctx)
	defer cancel()
	parameters, err := newPKCEParameters(provider)
	if err != nil {
		return Token{}, err
	}
	callback, redirect, err := beginRedirect(provider, parameters.state, paste)
	if err != nil {
		return Token{}, err
	}
	if callback != nil {
		defer func() { _ = callback.Close(ctx) }()
	}
	authURL, err := authorizationURL(provider, redirect, parameters.challenge, parameters.state)
	if err != nil {
		return Token{}, err
	}
	if openErr := open(authURL); openErr != nil {
		return Token{}, fmt.Errorf("open oauth authorization: %w", openErr)
	}
	grant, err := waitAuthorization(flowContext, callback, paste)
	if err != nil {
		return Token{}, err
	}
	if stateError := checkState(provider, grant, parameters.state); stateError != nil {
		return Token{}, stateError
	}
	if grant.code == "" {
		return Token{}, errors.New("missing authorization code")
	}
	exchangeGrant := authorization{code: grant.code, state: parameters.state}
	return exchange(flowContext, provider, exchangeGrant, parameters.verifier, redirect)
}

func beginRedirect(provider Provider, expectedState string, paste func(context.Context) (string, error)) (*callbackServer, string, error) {
	if provider.RedirectHost == "" && provider.BindHost == "" && provider.RedirectURI != "" {
		if paste == nil {
			return nil, "", errors.New("oauth manual code input is required")
		}
		return nil, provider.RedirectURI, nil
	}
	callback, err := startCallback(provider, expectedState)
	if err != nil {
		return nil, "", err
	}
	return callback, callback.redirect, nil
}

func newPKCEParameters(provider Provider) (pkceParameters, error) {
	verifier, challenge, err := verifierPair()
	if err != nil {
		return pkceParameters{}, fmt.Errorf("oauth PKCE verifier: %w", err)
	}
	if provider.NoState {
		return pkceParameters{verifier: verifier, challenge: challenge}, nil
	}
	state, err := randomToken()
	if err != nil {
		return pkceParameters{}, fmt.Errorf("oauth state: %w", err)
	}
	if provider.ID == "anthropic" {
		state = verifier
	}
	return pkceParameters{verifier: verifier, challenge: challenge, state: state}, nil
}

func authorizationURL(provider Provider, redirect, challenge, state string) (string, error) {
	if provider.ID == "openrouter" {
		return openRouterAuthorizationURL(provider, redirect, challenge)
	}
	authURL, err := url.Parse(provider.AuthorizeURL)
	if err != nil {
		return "", fmt.Errorf("parse oauth authorization URL: %w", err)
	}
	query := authURL.Query()
	query.Set("response_type", "code")
	query.Set("redirect_uri", redirect)
	if !provider.NoPKCE {
		query.Set("code_challenge", challenge)
		query.Set("code_challenge_method", "S256")
	}
	if !provider.NoState {
		query.Set("state", state)
	}
	if provider.ClientID != "" {
		query.Set("client_id", provider.ClientID)
	}
	if len(provider.Scopes) > 0 {
		query.Set("scope", strings.Join(provider.Scopes, " "))
	}
	provider.setResource(query)
	for key, value := range provider.ExtraAuthParams {
		query.Set(key, value)
	}
	authURL.RawQuery = query.Encode()
	return authURL.String(), nil
}

func waitAuthorization(ctx context.Context, callback *callbackServer, paste func(context.Context) (string, error)) (authorization, error) {
	pasted := startPasteWait(ctx, paste)
	var callbackResults <-chan callbackResult
	if callback != nil {
		callbackResults = callback.result
	}
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	select {
	case result := <-callbackResults:
		return authorization{code: result.code, state: result.state}, nil
	case result := <-pasted:
		return validatePastedAuthorization(result)
	case <-timer.C:
		return authorization{}, errors.New("oauth callback timed out")
	case <-ctx.Done():
		return authorization{}, fmt.Errorf("oauth authorization: %w", ctx.Err())
	}
}

func startPasteWait(ctx context.Context, paste func(context.Context) (string, error)) <-chan authorization {
	if paste == nil {
		return nil
	}
	pasted := make(chan authorization, 1)
	go func() {
		value, err := paste(ctx)
		if err != nil {
			pasted <- authorization{pasted: true, err: err}
			return
		}
		code, state := parseInput(value)
		pasted <- authorization{code: code, state: state, pasted: true}
	}()
	return pasted
}

func validatePastedAuthorization(result authorization) (authorization, error) {
	if result.err != nil {
		return authorization{}, fmt.Errorf("oauth paste: %w", result.err)
	}
	if result.code == "" {
		return authorization{}, errors.New("oauth paste returned no authorization code")
	}
	return result, nil
}

func checkState(provider Provider, grant authorization, expected string) error {
	if provider.NoState {
		return nil
	}
	if grant.pasted && grant.state == "" {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(grant.state), []byte(expected)) != 1 {
		return errors.New("OAuth state mismatch")
	}
	return nil
}

func verifierPair() (string, string, error) {
	verifier, err := randomToken()
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(digest[:]), nil
}

func randomToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func parseInput(input string) (string, string) {
	value := strings.TrimSpace(input)
	parsed, parseErr := url.Parse(value)
	if parseErr == nil && parsed.Query().Get("code") != "" {
		return parsed.Query().Get("code"), cmp.Or(parsed.Query().Get("state"), parsed.Fragment)
	}
	if strings.Contains(value, "#") {
		parts := strings.SplitN(value, "#", 2)
		return parts[0], parts[1]
	}
	if strings.Contains(value, "code=") {
		query, queryErr := url.ParseQuery(strings.TrimPrefix(value, "?"))
		if queryErr == nil {
			return query.Get("code"), query.Get("state")
		}
	}
	return value, ""
}

func exchange(ctx context.Context, provider Provider, grant authorization, verifier, redirect string) (Token, error) {
	if provider.ID == "openrouter" {
		return exchangeOpenRouter(ctx, provider, grant.code, verifier)
	}
	if provider.ID == "zai" {
		return ExchangeZAI(ctx, provider, grant.code, redirect, grant.state)
	}
	values := exchangeValues(provider, grant, verifier, redirect)
	var response object
	var err error
	if jsonCodeExchange(provider.ID) {
		response, err = jsonTokenRequest(ctx, provider, provider.TokenURL, values)
	} else {
		response, err = formTokenRequest(ctx, provider, provider.TokenURL, values)
	}
	if err != nil {
		return Token{}, err
	}
	token, err := tokenFromObject(response, "")
	if err != nil {
		return Token{}, err
	}
	return enrichExchangedToken(ctx, provider, token), nil
}

func enrichExchangedToken(ctx context.Context, provider Provider, token Token) Token {
	if provider.ID == "devin" && provider.SeatStatusURL != "" {
		return attachDevinIdentity(ctx, provider, token)
	}
	return token
}

func exchangeValues(provider Provider, grant authorization, verifier, redirect string) url.Values {
	values := url.Values{"code": {grant.code}, "code_verifier": {verifier}}
	if provider.ID == "devin" {
		return values
	}
	values.Set("grant_type", "authorization_code")
	values.Set("redirect_uri", redirect)
	if provider.ClientID != "" {
		values.Set("client_id", provider.ClientID)
	}
	if provider.ClientSecret != "" {
		values.Set("client_secret", provider.ClientSecret)
	}
	provider.setResource(values)
	if grant.state != "" && provider.ID != "chatgpt" && provider.Resource == "" {
		values.Set("state", grant.state)
	}
	return values
}

func Refresh(ctx context.Context, provider Provider, refresh string) (Token, error) {
	if err := checkRefreshSupported(provider); err != nil {
		return Token{}, err
	}
	if provider.ID == "cursor" {
		return CursorRefresh(ctx, provider, refresh)
	}
	endpoint, err := resolveRefreshEndpoint(ctx, provider)
	if err != nil {
		return Token{}, err
	}
	response, err := sendRefreshRequest(ctx, provider, endpoint, refreshValues(provider, refresh))
	if err != nil {
		return Token{}, err
	}
	if logoutErr := checkLogoutMarker(response); logoutErr != nil {
		return Token{}, logoutErr
	}
	token, err := tokenFromObject(response, refresh)
	if err != nil {
		return Token{}, err
	}
	return enrichRefreshedToken(ctx, provider, token), nil
}

func checkRefreshSupported(provider Provider) error {
	switch provider.ID {
	case "devin":
		return errors.New("devin uses a long-lived session token and does not refresh")
	case "muse-code":
		return errors.New("muse-code uses a minted subscription key and does not refresh")
	case "openrouter":
		return errors.New("openrouter uses a durable API key and does not refresh")
	case "zai":
		return errors.New("zai uses a durable minted key and does not refresh")
	default:
		if provider.NoRefresh {
			return fmt.Errorf("%s does not support token refresh", provider.ID)
		}
		return nil
	}
}

func refreshValues(provider Provider, refresh string) url.Values {
	values := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	if provider.ClientID != "" {
		values.Set("client_id", provider.ClientID)
	}
	if provider.ClientSecret != "" {
		values.Set("client_secret", provider.ClientSecret)
	}
	provider.setResource(values)
	return values
}

func sendRefreshRequest(ctx context.Context, provider Provider, endpoint string, values url.Values) (object, error) {
	if jsonRefresh(provider.ID) {
		return jsonTokenRequest(ctx, provider, endpoint, values)
	}
	return formTokenRequest(ctx, provider, endpoint, values)
}

func checkLogoutMarker(response object) error {
	shouldLogout, err := response.boolean("shouldLogout")
	if err != nil {
		return fmt.Errorf("decode oauth logout marker: %w", err)
	}
	if shouldLogout {
		return errors.New("invalid_grant: Cursor ended this session; run /login cursor again")
	}
	return nil
}

func resolveRefreshEndpoint(ctx context.Context, provider Provider) (string, error) {
	if provider.ID == "xai" && provider.IssuerURL != "" && provider.RefreshURL == "" {
		return ResolveXAITokenEndpoint(ctx, nil, provider)
	}
	return cmp.Or(provider.RefreshURL, provider.TokenURL), nil
}

func enrichRefreshedToken(ctx context.Context, provider Provider, token Token) Token {
	if provider.ID == "xai" {
		return attachXAIIdentity(ctx, provider, token)
	}
	return token
}

func jsonCodeExchange(id string) bool {
	return id == "anthropic" || id == "devin"
}

func jsonRefresh(id string) bool {
	return id == "anthropic" || id == "cursor"
}
