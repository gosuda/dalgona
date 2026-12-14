package main

import (
	"context"
	"io"
	"log/slog"
	"sync"

	"github.com/gosuda/dalgona/cmd/internal/herdr"
	"github.com/gosuda/dalgona/cmd/internal/tuiwire"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tui"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
)

func runClient(ctx context.Context, args []string, std stdio) int {
	cfg, err := loadConfig()
	if err != nil {
		return fail(std, 1, err)
	}
	dial, closeSession := headlessDial(cfg, std)
	defer closeSession()
	initial := std.remoteName(cfg.Remote)
	openRemotes := func() (*client.Remotes, error) {
		store, err := authStore(cfg)
		if err != nil {
			return nil, err
		}
		services := registry.New(registry.Options{Auth: store, Logger: slog.Default()})
		return client.NewRemotes(cfg, services), nil
	}
	env := app.CLIEnv{
		Product: config.ProductDalgona, Home: cfg.Home, Remote: initial,
		Dial: dial, Stdin: std.in, Stdout: std.out, Stderr: std.errOut,
		TUI: herdr.Wrap(herdr.Dalgona, cfg.Herdr.SubagentPanes, launchTUI(cfg, initial, openRemotes)),
	}
	return app.RunCLI(ctx, env, args)
}

func launchTUI(cfg config.Config, initial string, openRemotes func() (*client.Remotes, error)) app.TUIBackend {
	return tuiwire.Launch(initial, func(events tui.MachineEvents) (tui.Machines, error) {
		backend, err := client.CurrentBackend()
		if err != nil {
			return nil, err
		}
		remotes, err := openRemotes()
		if err != nil {
			return nil, err
		}
		set, err := client.NewEndpointSet(remotes, client.ConfiguredEndpoints(cfg, backend, remotes), observer{events: events}, client.ProtocolTUI)
		if err != nil {
			return nil, err
		}
		return machines{set: set}, nil
	})
}

func headlessDial(cfg config.Config, std stdio) (func(context.Context) (io.ReadWriteCloser, error), func()) {
	var session *client.Session
	open := sync.OnceValues(func() (*client.Session, error) {
		var err error
		session, err = openSession(cfg, std)
		return session, err
	})
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
			opened, err := open()
			if err != nil {
				return nil, err
			}
			return connect(ctx, opened)
		}, func() {
			if session != nil {
				_ = session.Close()
			}
		}
}
