package daemon

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

const mcpCallbackPath = "/callback"

type OAuthPrompt struct {
	Open  func(string) error
	Paste func(context.Context) (string, error)
}

type mcpResolved struct {
	resource oauth.Resource
	meta     oauth.ServerMetadata
	clientID string
	scopes   []string
}

func LoginMCP(ctx context.Context, cfg config.Config, name string, prompt OAuthPrompt) error {
	spec, err := mcpOAuthSpec(cfg, name)
	if err != nil {
		return err
	}
	registration, token, err := mcpAuthorize(ctx, name, spec, prompt)
	if err != nil {
		return err
	}
	store, err := auth.NewWithPatterns(cfg.Home, cfg.Secrets.Patterns, auth.WithBuiltinPatterns(cfg.Secrets.Builtin))
	if err != nil {
		return err
	}
	return mcpCommit(cfg.Home, store, name, registration, token)
}

func mcpOAuthSpec(cfg config.Config, name string) (config.MCPServerSpec, error) {
	spec, ok := cfg.MCPServers[name]
	if !ok {
		return spec, fmt.Errorf("mcp server %s is not configured", name)
	}
	if !spec.OAuth {
		return spec, fmt.Errorf("mcp server %s has no oauth value", name)
	}
	return spec, nil
}

func mcpAuthorize(ctx context.Context, name string, spec config.MCPServerSpec, prompt OAuthPrompt) (mcp.Registration, oauth.Token, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	resolved, err := mcpResolve(ctx, client, spec)
	if err != nil {
		return mcp.Registration{}, oauth.Token{}, err
	}
	provider := oauth.Provider{
		ID:           "mcp-" + name,
		AuthorizeURL: resolved.meta.AuthorizationEndpoint,
		TokenURL:     resolved.meta.TokenEndpoint,
		ClientID:     resolved.clientID,
		Scopes:       resolved.scopes,
		RedirectHost: "127.0.0.1",
		RedirectPort: spec.OAuthCallbackPort,
		RedirectPath: mcpCallbackPath,
		Resource:     resolved.resource.URL,
	}
	token, err := oauth.PKCE(ctx, provider, prompt.Open, prompt.Paste)
	if err != nil {
		return mcp.Registration{}, oauth.Token{}, err
	}
	registration := mcp.Registration{
		Resource:              resolved.resource.URL,
		Issuer:                resolved.meta.Issuer,
		AuthorizationEndpoint: resolved.meta.AuthorizationEndpoint,
		TokenEndpoint:         resolved.meta.TokenEndpoint,
		ClientID:              resolved.clientID,
		Scopes:                resolved.scopes,
	}
	return registration, token, nil
}

func mcpCommit(home string, store *auth.Store, name string, registration mcp.Registration, token oauth.Token) error {
	if err := mcp.WriteRegistration(home, name, registration); err != nil {
		return err
	}
	return store.SetCredential(mcp.CredentialKey(name), mcp.TokenCredential(registration.Resource, token))
}

func mcpResolve(ctx context.Context, client *http.Client, spec config.MCPServerSpec) (mcpResolved, error) {
	resolved := mcpResolved{}
	resource, err := oauth.DiscoverResource(ctx, client, spec.URL, wwwAuthenticate(ctx, client, spec.URL))
	if err != nil {
		return resolved, err
	}
	resolved.resource = resource
	meta, err := oauth.DiscoverServer(ctx, client, resource.AuthorizationServer)
	if err != nil {
		return resolved, err
	}
	resolved.meta = meta
	resolved.scopes = spec.OAuthScopes
	if len(resolved.scopes) == 0 {
		resolved.scopes = resource.Scopes
	}
	resolved.clientID = spec.OAuthClientID
	if resolved.clientID != "" {
		return resolved, nil
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", spec.OAuthCallbackPort, mcpCallbackPath)
	resolved.clientID, err = oauth.Register(ctx, client, meta, redirectURI, resolved.scopes)
	if err != nil {
		return resolved, err
	}
	return resolved, nil
}

func wwwAuthenticate(ctx context.Context, client *http.Client, rawURL string) string {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	response, err := client.Do(request)
	if err != nil {
		return ""
	}
	header := ""
	if response.StatusCode == http.StatusUnauthorized {
		header = response.Header.Get("WWW-Authenticate")
	}
	_ = response.Body.Close()
	return header
}
