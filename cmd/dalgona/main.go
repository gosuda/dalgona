package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool/search"
	"github.com/gosuda/dalgona/internal/dal/tool/webfetch"
)

const binary = "dalgona"

type stdio struct {
	in          io.Reader
	out, errOut io.Writer
	machineSelection
}

func (s stdio) Read(p []byte) (int, error)  { return s.in.Read(p) }
func (s stdio) Write(p []byte) (int, error) { return s.out.Write(p) }

type commandWriteError struct {
	message string
	cause   error
}

func (e *commandWriteError) Error() string { return e.message }
func (e *commandWriteError) Unwrap() error { return e.cause }

func main() {
	if err := config.AnchorHome(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", binary, err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], stdio{in: os.Stdin, out: os.Stdout, errOut: os.Stderr})
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, std stdio) int {
	if len(args) > 0 {
		if command, ok := hidden[args[0]]; ok {
			return command(args[1:], std)
		}
	}
	selection, args, err := splitMachineFlags(args)
	if err != nil {
		return fail(std, 2, err)
	}
	std.machineSelection = selection
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintf(std.out, "%s %s\n", binary, config.Version())
		return 0
	}
	command, rest := dispatch(args)
	return command(ctx, rest, std)
}

func dispatch(args []string) (func(context.Context, []string, stdio) int, []string) {
	if len(args) > 0 {
		if command, ok := commands[args[0]]; ok {
			return command, args[1:]
		}
	}
	return runClient, args
}

var hidden = map[string]func([]string, stdio) int{
	"__shim":               func(args []string, _ stdio) int { return runner.ShimMain(args) },
	"__provision-auth":     func(args []string, std stdio) int { return runner.ProvisionAuthMain(args, std.in, std.out) },
	"__search":             func(args []string, std stdio) int { return search.Main(args, std.out) },
	"__search-index":       func(args []string, std stdio) int { return search.BuildMain(args, std.out) },
	"__fetch":              func(args []string, std stdio) int { return webfetch.Main(args, std.out) },
	diagram.WorkerArgument: func(args []string, std stdio) int { return diagram.WorkerMain(args, std.in, std.out, std.errOut) },
}

var commands = map[string]func(context.Context, []string, stdio) int{
	"daemon":      runDaemon,
	"service":     runService,
	"bridge":      runBridge,
	"exec-server": runExecServer,
	"web":         runWeb,
	"pull":        runPull,
	"runner":      runRunner,
	"cloud":       runCloud,
	"run":         runWorkflow,
	"restart":     runRestart,
	"doctor":      runDoctor,
	"acp":         runACP,
	"mcp":         runMCP,
	"failures":    runFailures,
	"onboard":     runOnboard,
	"pair":        runPairing,
}

func fail(std stdio, code int, err error) int {
	fmt.Fprintf(std.errOut, "%s: %v\n", binary, err)
	return code
}
