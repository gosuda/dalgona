package main

import (
	"context"
	"log/slog"
	"net"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
	"github.com/gosuda/dalgona/internal/dalgona/webui"
)

func loadConfig() (config.Config, error) {
	cfg, err := config.Load(config.ProductDalgona, "", config.Flags{})
	if err != nil {
		return config.Config{}, err
	}
	if err := config.InstallTLSRoots(cfg.TLSCAFile); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func openSession(cfg config.Config, std stdio) (*client.Session, error) {
	if name := std.remoteName(cfg.Remote); name != "" {
		store, err := authStore(cfg)
		if err != nil {
			return nil, err
		}
		services := registry.New(registry.Options{Auth: store, Logger: slog.New(slog.NewTextHandler(std.errOut, nil))})
		return client.Remote(client.NewRemotes(cfg, services), name), nil
	}
	session, _, err := localSession(cfg.Home)
	return session, err
}

func sessionDialer(session *client.Session) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) { return connect(ctx, session) }
}

func runWeb(ctx context.Context, args []string, std stdio) int {
	if len(args) != 0 {
		return usage(std, "web")
	}
	cfg, err := loadConfig()
	if err != nil {
		return fail(std, 1, err)
	}
	session, err := openSession(cfg, std)
	if err != nil {
		return fail(std, 1, err)
	}
	defer func() { _ = session.Close() }()
	web := webui.Config{Listen: cfg.Web.Listen, Token: cfg.Web.Token, CertFile: cfg.Web.CertFile, KeyFile: cfg.Web.KeyFile}
	if cfg.Web.CertFile != "" && cfg.Web.KeyFile != "" {
		pairing, err := pairingSession(session, cfg.Home)
		if err != nil {
			return fail(std, 1, err)
		}
		if pairing != session {
			defer func() { _ = pairing.Close() }()
		}
		web.PairingDial = pairing.Connect
	}
	if err := webui.Serve(ctx, web, sessionDialer(session), std.errOut); err != nil {
		return fail(std, 1, err)
	}
	return 0
}

func pairingSession(session *client.Session, home string) (*client.Session, error) {
	if session.Endpoint().Remote == "" {
		return session, nil
	}
	local, _, err := localSession(home)
	return local, err
}
