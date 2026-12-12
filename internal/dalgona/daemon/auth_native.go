package daemon

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
	"github.com/gosuda/dalgona/internal/dalgona/report"
)

const (
	reporterTargetID  = "failure-reporting"
	reporterMethodApp = "app"
)

type dalgonaAuthCatalog struct {
	home           string
	config         func(*agent.Host) (config.Config, error)
	now            func() time.Time
	homeOverridden bool
}

func newAuthService(home string, loopback, homeOverridden bool, logger *slog.Logger) *rpcserver.AuthService {
	return rpcserver.NewAuthService(rpcserver.AuthServiceOptions{
		Catalog:  newAuthCatalog(home, homeOverridden, time.Now),
		Logger:   logger,
		Loopback: loopback,
	})
}

func newAuthCatalog(home string, homeOverridden bool, now func() time.Time) *dalgonaAuthCatalog {
	return &dalgonaAuthCatalog{
		home:           home,
		config:         func(host *agent.Host) (config.Config, error) { return loadAuthConfig(home, host) },
		now:            now,
		homeOverridden: homeOverridden,
	}
}

func loadAuthConfig(home string, host *agent.Host) (config.Config, error) {
	resolved := home
	if resolved == "" && host != nil {
		resolved = host.Config().Home
	}
	if resolved != "" {
		return config.LoadWithHome(config.ProductDalgona, resolved, "", config.Flags{})
	}
	return config.Load(config.ProductDalgona, "", config.Flags{})
}

func (c *dalgonaAuthCatalog) List(_ context.Context, host *agent.Host, threadID string, loopback bool) ([]rpcserver.AuthTargetEntry, error) {
	cfg, err := c.config(host)
	if err != nil {
		return nil, err
	}
	entries := []rpcserver.AuthTargetEntry{}
	for _, name := range slices.Sorted(maps.Keys(cfg.MCPServers)) {
		if cfg.MCPServers[name].OAuth {
			target := rpc.AuthTarget{Kind: rpc.AuthKindMCP, Name: name, ThreadID: threadID}
			entries = append(entries, c.mcpEntry(host, cfg, target, cfg.MCPServers[name], loopback))
		}
	}
	entries = append(entries, c.reporter(cfg))
	return entries, nil
}

func (c *dalgonaAuthCatalog) Resolve(_ context.Context, host *agent.Host, target rpc.AuthTarget, loopback bool) (rpcserver.AuthTargetEntry, bool, error) {
	switch target.Kind {
	case rpc.AuthKindMCP:
		cfg, err := c.config(host)
		if err != nil {
			return rpcserver.AuthTargetEntry{}, true, err
		}
		spec, err := mcpOAuthSpec(cfg, target.Name)
		if err != nil {
			return rpcserver.AuthTargetEntry{}, true, invalidNative(err.Error())
		}
		return c.mcpEntry(host, cfg, target, spec, loopback), true, nil
	case rpc.AuthKindReporter:
		if target.ID != reporterTargetID {
			return rpcserver.AuthTargetEntry{}, true, invalidNative("the reporter target id must be " + reporterTargetID)
		}
		cfg, err := c.config(host)
		if err != nil {
			return rpcserver.AuthTargetEntry{}, true, err
		}
		return c.reporter(cfg), true, nil
	}
	return rpcserver.AuthTargetEntry{}, false, nil
}

func (c *dalgonaAuthCatalog) mcpEntry(host *agent.Host, cfg config.Config, target rpc.AuthTarget, spec config.MCPServerSpec, loopback bool) rpcserver.AuthTargetEntry {
	target = rpc.AuthTarget{Kind: rpc.AuthKindMCP, Name: target.Name, ThreadID: target.ThreadID}
	entry := rpcserver.NewAuthTargetEntry(target, "mcp/"+target.Name, target.Name)
	store := host.Auth()
	if store == nil {
		entry.Descriptor.UnavailableReason = "the credential store is not available"
		return entry
	}
	options := mcp.AuthOptions{Name: target.Name, URL: spec.URL, OAuth: true, OAuthClientID: spec.OAuthClientID, Home: cfg.Home, Store: store}
	entry.Descriptor.SignedIn = mcp.AuthStatus(options) == mcp.AuthOAuth
	entry.Forget = func() error { return store.Logout(mcp.CredentialKey(target.Name)) }
	work := func(ctx context.Context, prompt rpcserver.AuthPrompt) error {
		registration, token, err := mcpAuthorize(ctx, target.Name, spec, OAuthPrompt{Open: prompt.Open, Paste: prompt.Paste})
		if err != nil {
			return err
		}
		return mcpCommit(cfg.Home, store, target.Name, registration, token)
	}
	entry.Workers[rpc.AuthFlowManualCode] = work
	if loopback {
		entry.Workers[rpc.AuthFlowBrowserCallback] = work
	}
	return entry
}

func (c *dalgonaAuthCatalog) reporter(cfg config.Config) rpcserver.AuthTargetEntry {
	entry := rpcserver.NewAuthTargetEntry(rpc.AuthTarget{Kind: rpc.AuthKindReporter, ID: reporterTargetID}, "reporter", "Failure reporting")
	inspection := report.Inspect(cfg.Home, cfg.FailureReports.Auth, c.now())
	entry.Descriptor.SignedIn = inspection.Authorization == report.AuthorizationReady
	entry.Forget = func() error { return report.ForgetAppToken(cfg.Home) }
	entry.Descriptor.UnavailableReason = c.reporterBlock(cfg, inspection)
	if entry.Descriptor.UnavailableReason == "" {
		entry.Workers[rpc.AuthFlowDeviceCode] = func(ctx context.Context, prompt rpcserver.AuthPrompt) error {
			return report.AcquireAppToken(ctx, cfg.Home, prompt.Show)
		}
	}
	return entry
}

func (c *dalgonaAuthCatalog) reporterBlock(cfg config.Config, inspection report.Inspection) string {
	switch {
	case c.homeOverridden:
		return "failure reporting is off for an overridden home"
	case cfg.FailureReports.Auth != reporterMethodApp:
		return "gh mode uses the active github.com account from gh; no login runs"
	case inspection.Authorization == report.AuthorizationUnavailable:
		return "failure reporting authorization is unavailable in this build"
	case !report.ConsentValid(cfg.Home, reporterMethodApp):
		return "accept the failure reporting consent with dalgona failures reporting on before you authorize"
	}
	return ""
}

func decodeNative[T any](params jsontext.Value) (T, error) {
	var p T
	if len(params) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return p, invalidNative("invalid params: " + err.Error())
	}
	return p, nil
}

func encodeNative(v any) (jsontext.Value, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode native result: %w", err)
	}
	return raw, nil
}

func invalidNative(message string) error { return nativeFailure(rpc.ErrorInvalidParams, message) }

func nativeFailure(kind rpc.ErrorKind, message string) error {
	native := rpc.NativeKind(kind)
	return &rpc.RPCError{Code: native.Code, Message: message, Data: native.Data}
}
