package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/gosuda/dalgona/cmd/internal/herdr"
	"github.com/gosuda/dalgona/cmd/internal/tuiwire"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/advisor"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool/search"
)

const binary = "dal"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == diagram.WorkerArgument {
		return diagram.WorkerMain(args[1:], stdin, stdout, stderr)
	}
	if err := config.AnchorHome(); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", binary, err)
		return 1
	}
	if code, handled := runSubcommand(ctx, args, stdout, stderr); handled {
		return code
	}
	home := config.ProductDal.Home()
	local := newInProcess(ctx, home, scanHostFlags(args))
	env := app.CLIEnv{
		Product: config.ProductDal, Home: home, Dial: local.dial,
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
		TUI: herdr.Wrap(herdr.Dal, false, tuiwire.Local(local.dial)),
	}
	code := app.RunCLI(ctx, env, args)
	if err := local.Close(); err != nil {
		fmt.Fprintf(stderr, "%s: close: %v\n", binary, err)
		return max(code, 1)
	}
	return code
}

func runSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "__shim":
		return runner.ShimMain(args[1:]), true
	case "__search":
		return search.Main(args[1:], stdout), true
	case "__search-index":
		return search.BuildMain(args[1:], stdout), true
	case "failures":
		return runFailures(ctx, config.ProductDal.Home(), args[1:], stdout, stderr), true
	case "run":
		return runRecipe(ctx, config.ProductDal.Home(), args[1:], stdout, stderr), true
	case "--version":
		fmt.Fprintf(stdout, "%s %s\n", binary, config.Version())
		return 0, true
	}
	return 0, false
}

type servedPipe struct {
	net.Conn
	closeOnce func() error
}

func (p *servedPipe) Close() error { return p.closeOnce() }

func newServedPipe(conn net.Conn, served <-chan error) *servedPipe {
	return &servedPipe{Conn: conn, closeOnce: sync.OnceValue(func() error { return errors.Join(conn.Close(), <-served) })}
}

type localHost struct {
	host     *agent.Host
	log      *slog.Logger
	advisors *advisor.Registry
	close    func() error
}

type inProcess struct {
	open    func() (localHost, error)
	started atomic.Pointer[localHost]
}

func newInProcess(ctx context.Context, home string, flags config.Flags) *inProcess {
	p := &inProcess{}
	p.open = sync.OnceValues(func() (localHost, error) {
		local, err := startHost(ctx, home, flags)
		if err == nil {
			p.started.Store(&local)
		}
		return local, err
	})
	return p
}

func startHost(ctx context.Context, home string, flags config.Flags) (localHost, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return localHost{}, err
	}
	logger, closeLog, err := openLog(home)
	if err != nil {
		return localHost{}, err
	}
	advisors := advisor.NewRegistry()
	host, closeHost, err := app.NewHost(ctx, app.Options{
		Product: config.ProductDal, Cwd: cwd, Flags: flags, Logger: logger, Advisors: advisors, Batteries: evalBatteries,
	})
	if err != nil {
		return localHost{}, errors.Join(err, closeLog())
	}
	closeAll := func() error { return errors.Join(closeHost(), closeLog()) }
	return localHost{host: host, log: logger, advisors: advisors, close: closeAll}, nil
}

func scanHostFlags(args []string) config.Flags {
	if isSubcommand(args) {
		return config.Flags{}
	}
	var flags config.Flags
	for i := 0; i < len(args); i++ {
		if stopScanningFlags(args[i]) {
			break
		}
		name, value, ok := consumeFlagArg(args, &i)
		if !ok {
			break
		}
		applyHostFlag(&flags, name, value)
	}
	return flags
}

func isSubcommand(args []string) bool {
	return len(args) == 0 || slices.Contains([]string{"login", "logout", "models", "export", "run"}, args[0])
}

func stopScanningFlags(arg string) bool {
	return arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-")
}

func consumeFlagArg(args []string, index *int) (string, string, bool) {
	name, value, hasEq := splitFlagArg(args[*index])
	if hasEq || !flagTakesValue(name) {
		return name, value, true
	}
	if *index+1 >= len(args) {
		return "", "", false
	}
	*index++
	return name, args[*index], true
}

func splitFlagArg(arg string) (string, string, bool) {
	trimmed := strings.TrimPrefix(arg, "-")
	trimmed = strings.TrimPrefix(trimmed, "-")
	return strings.Cut(trimmed, "=")
}

func flagTakesValue(name string) bool {
	switch name {
	case "p", "resume", "m", "preset", "gate", "approval", "sandbox", "C":
		return true
	}
	return false
}

func applyHostFlag(flags *config.Flags, name, value string) {
	switch name {
	case "preset":
		flags.Preset = value
	case "gate":
		flags.Gate = value
	}
}

func (p *inProcess) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	local, err := p.open()
	if err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	served := make(chan error, 1)
	go func() {
		options := rpcserver.ServeOptions{Logger: local.log, Advisors: local.advisors}
		served <- rpcserver.ServeWith(context.WithoutCancel(ctx), server, local.host, options)
	}()
	return newServedPipe(client, served), nil
}

func (p *inProcess) Close() error {
	if local := p.started.Load(); local != nil {
		return local.close()
	}
	return nil
}

func openLog(home string) (*slog.Logger, func() error, error) {
	if homeErr := auth.ProtectHomeTree(home); homeErr != nil {
		return nil, nil, fmt.Errorf("create %s: %w", home, homeErr)
	}
	file, err := os.OpenFile(filepath.Join(home, "dal.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("open dal.log: %w", err)
	}
	return slog.New(slog.NewTextHandler(file, &slog.HandlerOptions{Level: slog.LevelInfo})), file.Close, nil
}
