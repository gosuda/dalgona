package oauth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	xaiDefaultIssuer     = "https://auth.x.ai"
	xaiDiscoveryTimeout  = 15 * time.Second
	xaiDiscoveryCacheTTL = time.Hour
	xaiDiscoveryCacheCap = 64
	xaiBillingBaseURL    = "https://cli-chat-proxy.grok.com"
	xaiBillingPath       = "/v1/billing"
	xaiDefaultBillingFmt = "credits"
)

type xaiDiscoveryKey struct {
	issuer string
	client *http.Client
}

type xaiDiscoveryEntry struct {
	endpoint  string
	expiresAt time.Time
}

var (
	xaiDiscoveryMu    sync.Mutex
	xaiDiscoveryCache = map[xaiDiscoveryKey]xaiDiscoveryEntry{}
)

func ValidateXAIEndpoint(rawURL, field string) (string, error) {
	return validatePinnedHost(rawURL, field, isXAIAuthHost)
}

func ValidateXAIBillingEndpoint(rawURL, field string) (string, error) {
	return validatePinnedHost(rawURL, field, isXAIBillingHost)
}

func XAIBillingURL(format string) (string, error) {
	parsed, err := url.Parse(xaiBillingBaseURL + xaiBillingPath)
	if err != nil {
		return "", fmt.Errorf("invalid xAI billing URL: %w", err)
	}
	if format != "" {
		query := parsed.Query()
		query.Set("format", format)
		parsed.RawQuery = query.Encode()
	}
	return ValidateXAIBillingEndpoint(parsed.String(), "billing_url")
}

func DefaultXAIBillingURL() (string, error) {
	return XAIBillingURL(xaiDefaultBillingFmt)
}

func validatePinnedHost(rawURL, field string, allow func(string) bool) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return "", fmt.Errorf("invalid xAI %s: %s", field, rawURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || !allow(host) {
		return "", fmt.Errorf("invalid xAI %s: %s", field, rawURL)
	}
	return rawURL, nil
}

func isXAIAuthHost(host string) bool {
	return host == "x.ai" || strings.HasSuffix(host, ".x.ai")
}

func isXAIBillingHost(host string) bool {
	return host == "grok.com" || strings.HasSuffix(host, ".grok.com")
}

func ResolveXAITokenEndpoint(ctx context.Context, client *http.Client, provider Provider) (string, error) {
	if provider.IssuerURL == "" {
		return provider.TokenURL, nil
	}
	base := strings.TrimRight(provider.IssuerURL, "/")
	if _, err := ValidateXAIEndpoint(base, "issuer"); err != nil {
		return "", err
	}
	endpoint, err := DiscoverXAITokenEndpoint(ctx, client, base)
	if err == nil {
		return endpoint, nil
	}
	if ctx.Err() == nil && provider.TokenURL != "" {
		return provider.TokenURL, nil
	}
	return "", err
}

func DiscoverXAITokenEndpoint(ctx context.Context, client *http.Client, issuer string) (string, error) {
	base := strings.TrimRight(cmp.Or(issuer, xaiDefaultIssuer), "/")
	if _, err := ValidateXAIEndpoint(base, "issuer"); err != nil {
		return "", err
	}
	key := xaiDiscoveryKey{issuer: base, client: client}
	if cached, ok := cachedXAITokenEndpoint(key, time.Now()); ok {
		return cached, nil
	}
	endpoint, err := fetchXAITokenEndpoint(ctx, client, base)
	if err != nil {
		return "", err
	}
	storeXAITokenEndpoint(key, endpoint, time.Now())
	return endpoint, nil
}

func fetchXAITokenEndpoint(ctx context.Context, client *http.Client, base string) (string, error) {
	endpoint := base + "/.well-known/openid-configuration"
	discoverCtx, cancel := context.WithTimeout(ctx, xaiDiscoveryTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(discoverCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("xAI OIDC discovery request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := doWith(noRedirectClient(client, xaiDiscoveryTimeout), request)
	if err != nil {
		return "", fmt.Errorf("xAI OIDC discovery: %w", err)
	}
	if response.status != http.StatusOK {
		return "", fmt.Errorf("xAI OIDC discovery returned HTTP %d", response.status)
	}
	return decodeXAITokenEndpoint(response)
}

func decodeXAITokenEndpoint(response wireResponse) (string, error) {
	decoded, err := response.object()
	if err != nil {
		return "", fmt.Errorf("xAI OIDC discovery: %w", err)
	}
	tokenEndpoint, err := decoded.string("token_endpoint")
	if err != nil {
		return "", fmt.Errorf("xAI OIDC token_endpoint: %w", err)
	}
	tokenEndpoint = strings.TrimSpace(tokenEndpoint)
	if tokenEndpoint == "" {
		return "", errors.New("xAI OIDC discovery response is missing token_endpoint")
	}
	return ValidateXAIEndpoint(tokenEndpoint, "token_endpoint")
}

func cachedXAITokenEndpoint(key xaiDiscoveryKey, now time.Time) (string, bool) {
	xaiDiscoveryMu.Lock()
	defer xaiDiscoveryMu.Unlock()
	entry, ok := xaiDiscoveryCache[key]
	if !ok || !now.Before(entry.expiresAt) {
		delete(xaiDiscoveryCache, key)
		return "", false
	}
	return entry.endpoint, true
}

func storeXAITokenEndpoint(key xaiDiscoveryKey, endpoint string, now time.Time) {
	xaiDiscoveryMu.Lock()
	defer xaiDiscoveryMu.Unlock()
	if len(xaiDiscoveryCache) >= xaiDiscoveryCacheCap {
		clear(xaiDiscoveryCache)
	}
	xaiDiscoveryCache[key] = xaiDiscoveryEntry{
		endpoint:  endpoint,
		expiresAt: now.Add(xaiDiscoveryCacheTTL),
	}
}

func FetchXAIIdentity(ctx context.Context, client *http.Client, userInfoURL, accessToken string) (string, string) {
	token := strings.TrimSpace(accessToken)
	if token == "" || userInfoURL == "" {
		return "", ""
	}
	userCtx, cancel := context.WithTimeout(ctx, xaiDiscoveryTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(userCtx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return "", ""
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	response, err := doWith(noRedirectClient(client, xaiDiscoveryTimeout), request)
	if err != nil || response.requireSuccess() != nil {
		return "", ""
	}
	decoded, err := response.object()
	if err != nil {
		return "", ""
	}
	sub, _ := optionalString(decoded, "sub")
	email, _ := optionalString(decoded, "email")
	return strings.TrimSpace(sub), strings.ToLower(strings.TrimSpace(email))
}

func attachXAIIdentity(ctx context.Context, provider Provider, token Token) Token {
	if token.Account == "" {
		token.Account = jwtSubject(token.Access)
	}
	if provider.UserInfoURL != "" {
		sub, email := FetchXAIIdentity(ctx, nil, provider.UserInfoURL, token.Access)
		token.Account = cmp.Or(sub, token.Account)
		token.Email = cmp.Or(email, token.Email)
	}
	return token
}
