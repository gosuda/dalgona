package daemon

import (
	"context"
	"log/slog"
	"maps"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type NativeOptions struct {
	Home           string
	Batteries      *battery.Daemon
	Logger         *slog.Logger
	LoopbackAuth   bool
	HomeOverridden bool
}

type Native struct {
	home           string
	homeOverridden bool
	log            *slog.Logger
	batteries      *battery.Daemon
	remotes        map[string]rpcserver.Extension
	logins         *rpcserver.AuthService
	mcpConfig      *mcpConfigService
	reporting      map[string]rpcserver.Extension
	topology       *topologyTracker
	recipes        *recipeRunner
	lsp            *lspPool
	quotasOnce     sync.Once
	quotas         *auth.QuotaFetcher
}

func NewNative(opts NativeOptions) *Native {
	batteries := opts.Batteries
	if batteries == nil {
		batteries = &battery.Daemon{}
	}
	lsp := newLSPPool(defaultLSPIdleTTL, defaultMaxLSPSessions)
	topology := newTopologyTracker()
	recipes := newRecipeRunner(topology, batteries.Postbox, opts.Logger)
	batteries.OnClose(func() error {
		recipes.close()
		return lsp.close()
	})
	return &Native{
		home:           opts.Home,
		homeOverridden: opts.HomeOverridden,
		log:            opts.Logger,
		batteries:      batteries,
		remotes:        remoteExtensions(batteries),
		logins:         newAuthService(opts.Home, opts.LoopbackAuth, opts.HomeOverridden, opts.Logger),
		mcpConfig:      newMCPConfigService(batteries),
		reporting:      reportingOperations(batteries.ReloadReporter),
		topology:       topology,
		recipes:        recipes,
		lsp:            lsp,
	}
}

func (n *Native) Close() error {
	if n.recipes != nil {
		n.recipes.close()
	}
	if n.lsp == nil {
		return nil
	}
	return n.lsp.close()
}

func (n *Native) RecordTopology(threadID string, snap orchestrate.TopologySnapshot) {
	n.topology.record(threadID, snap)
}

func (n *Native) ClearTopology(threadID string) {
	n.topology.clear(threadID)
}

func (n *Native) TopologySnapshot(threadID string) (orchestrate.TopologySnapshot, bool) {
	return n.topology.lookup(threadID)
}

func (n *Native) SubscribeTopology(threadID string, fn func(rpc.TopologyUpdatedNotification)) func() {
	return n.topology.Subscribe(threadID, fn)
}

func (n *Native) RecipeRunHook(host *agent.Host) func(context.Context, rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
	return n.recipes.hook(host)
}

func (n *Native) quotaFetcher(host *agent.Host) *auth.QuotaFetcher {
	if host != nil {
		if quotas := host.Quotas(); quotas != nil {
			return quotas
		}
	}
	n.quotasOnce.Do(func() {
		n.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{Store: host.Auth()})
	})
	return n.quotas
}

func (n *Native) onThreadStarted(ctx context.Context, thread *agent.Thread) {
	if err := orchestrate.EmitSessionStart(ctx, thread, n.batteries.Scripts); err != nil && n.log != nil {
		n.log.Warn("plugins: session_start hook failed", "thread", thread.ID(), "error", err)
	}
}

func (n *Native) Register(host *agent.Host, opts *rpcserver.ServeOptions) {
	if opts.Extensions == nil {
		opts.Extensions = map[string]rpcserver.Extension{}
	}
	if opts.OperationExtensions == nil {
		opts.OperationExtensions = map[string]rpcserver.Extension{}
	}
	maps.Copy(opts.Extensions, n.remotes)
	maps.Copy(opts.Extensions, diagnosticsExtensions(n.home))
	maps.Copy(opts.Extensions, reportingExtensions())
	maps.Copy(opts.Extensions, n.mcpConfig.extensions(host))
	maps.Copy(opts.Extensions, mailExtensions(n.batteries.Postbox))
	maps.Copy(opts.Extensions, pluginExtensions(host, n.batteries))
	maps.Copy(opts.OperationExtensions, n.reporting)
	maps.Copy(opts.OperationExtensions, n.mcpConfig.operations(host))
	registerDaltoki(n.batteries.Daltoki(), opts.Extensions, opts.OperationExtensions)
	opts.Auth = n.logins
	n.registerHooks(host, opts)
}

func (n *Native) registerHooks(host *agent.Host, opts *rpcserver.ServeOptions) {
	if opts.Quotas == nil {
		opts.Quotas = n.quotaFetcher(host)
	}
	if opts.TopologyHook == nil {
		opts.TopologyHook = n.topology.hook
	}
	if opts.TopologySubscribe == nil {
		opts.TopologySubscribe = n.topology.Subscribe
	}
	if opts.RecipeRunHook == nil {
		opts.RecipeRunHook = n.recipes.hook(host)
	}
	if opts.BugSubmit == nil {
		opts.BugSubmit = bugBundleSubmitter(n.home, n.homeOverridden)
	}
	if opts.LSPQuery == nil {
		opts.LSPQuery = n.lsp.queryHook(host)
	}
	if opts.OnThreadStarted == nil {
		opts.OnThreadStarted = n.onThreadStarted
	}
}
