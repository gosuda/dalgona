package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	openRouterAuthorizeURL = "https://openrouter.ai/auth"
	openRouterKeyEndpoint  = "https://openrouter.ai/api/v1/auth/keys"
	openRouterCallbackPort = 54549
)

func openRouterProvider() Provider {
	return Provider{
		ID:                "openrouter",
		AuthorizeURL:      openRouterAuthorizeURL,
		TokenURL:          openRouterKeyEndpoint,
		RedirectHost:      "localhost",
		BindHost:          "127.0.0.1",
		RedirectPort:      openRouterCallbackPort,
		AllowPortFallback: true,
		RedirectPath:      "/callback",
		NoState:           true,
		NoRefresh:         true,
	}
}

func openRouterAuthorizationURL(provider Provider, redirect, challenge string) (string, error) {
	authURL, err := url.Parse(provider.AuthorizeURL)
	if err != nil {
		return "", fmt.Errorf("parse oauth authorization URL: %w", err)
	}
	query := authURL.Query()
	query.Set("callback_url", redirect)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	for key, value := range provider.ExtraAuthParams {
		query.Set(key, value)
	}
	authURL.RawQuery = query.Encode()
	return authURL.String(), nil
}

func exchangeOpenRouter(ctx context.Context, provider Provider, code, verifier string) (Token, error) {
	values := url.Values{
		"code":                  {code},
		"code_verifier":         {verifier},
		"code_challenge_method": {"S256"},
	}
	decoded, err := jsonTokenRequest(ctx, provider, provider.TokenURL, values)
	if err != nil {
		return Token{}, err
	}
	key, err := firstOptionalString(decoded, "key", "api_key")
	if err != nil {
		return Token{}, fmt.Errorf("decode openrouter key: %w", err)
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Token{}, errors.New("openrouter oauth response has no key")
	}
	return Token{Access: key}, nil
}
