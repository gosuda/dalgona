package daemon

import (
	"log/slog"
	"maps"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

type NativeOptions struct {
	Home           string
	Batteries      *battery.Daemon
	Logger         *slog.Logger
	LoopbackAuth   bool
	HomeOverridden bool
}

type Native struct {
	home      string
	batteries *battery.Daemon
	remotes   map[string]rpcserver.Extension
	logins    *rpcserver.AuthService
	mcpConfig *mcpConfigService
	reporting map[string]rpcserver.Extension
}

func NewNative(opts NativeOptions) *Native {
	batteries := opts.Batteries
	if batteries == nil {
		batteries = &battery.Daemon{}
	}
	return &Native{
		home:      opts.Home,
		batteries: batteries,
		remotes:   remoteExtensions(batteries),
		logins:    newAuthService(opts.LoopbackAuth, opts.HomeOverridden, opts.Logger),
		mcpConfig: newMCPConfigService(batteries),
		reporting: reportingOperations(batteries.ReloadReporter),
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
	maps.Copy(opts.OperationExtensions, n.reporting)
	maps.Copy(opts.OperationExtensions, n.mcpConfig.operations(host))
	registerDaltoki(n.batteries.Daltoki(), opts.Extensions, opts.OperationExtensions)
	opts.Auth = n.logins
}
