package main

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type machineSelection struct {
	remote string
	local  bool
}

func (s machineSelection) remoteName(configured string) string {
	if s.local {
		return ""
	}
	return cmp.Or(s.remote, configured)
}

type machineFlagParser struct {
	selection     machineSelection
	remoteSet     bool
	sawPositional bool
	rest          []string
}

var passthroughValueFlags = map[string]bool{"p": true, "resume": true, "m": true, "preset": true, "gate": true, "approval": true, "sandbox": true, "C": true}

func splitMachineFlags(args []string) (machineSelection, []string, error) {
	p := machineFlagParser{rest: make([]string, 0, len(args))}
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			p.rest = append(p.rest, args[i:]...)
			break
		}
		next, err := p.step(args, i)
		if err != nil {
			return machineSelection{}, nil, err
		}
		i = next
	}
	if p.selection.local && p.remoteSet {
		return machineSelection{}, nil, errors.New("--local cannot be combined with --remote")
	}
	return p.selection, p.rest, nil
}

func (p *machineFlagParser) step(args []string, i int) (int, error) {
	arg := args[i]
	if value, ok := strings.CutPrefix(arg, "--remote="); ok {
		p.selection.remote, p.remoteSet = value, true
		return i, nil
	}
	if arg == "--remote" {
		if i+1 == len(args) {
			return i, errors.New("--remote needs a name")
		}
		p.selection.remote, p.remoteSet = args[i+1], true
		return i + 1, nil
	}
	if arg == "--local" && !p.sawPositional {
		p.selection.local = true
		return i, nil
	}
	return p.passthrough(args, i)
}

func (p *machineFlagParser) passthrough(args []string, i int) (int, error) {
	arg := args[i]
	if next, handled, err := p.valueFlag(args, i); handled || err != nil {
		return next, err
	}
	if isInlinePassthroughFlag(arg) {
		p.rest = append(p.rest, arg)
		return i, nil
	}
	if !strings.HasPrefix(arg, "-") {
		p.sawPositional = true
	}
	p.rest = append(p.rest, arg)
	return i, nil
}

func (p *machineFlagParser) valueFlag(args []string, i int) (int, bool, error) {
	if !takesValue(args[i]) {
		return i, false, nil
	}
	if i+1 == len(args) {
		return i, true, errors.New(missingValueMessage(args[i]))
	}
	p.rest = append(p.rest, args[i], args[i+1])
	return i + 1, true, nil
}

func takesValue(arg string) bool {
	name, ok := strings.CutPrefix(arg, "-")
	if !ok {
		return false
	}
	name = strings.TrimPrefix(name, "-")
	return passthroughValueFlags[name]
}

func missingValueMessage(arg string) string {
	switch arg {
	case "--preset":
		return "--preset needs a name"
	case "--gate":
		return "--gate needs a command"
	default:
		return arg + " needs a value"
	}
}

func isInlinePassthroughFlag(arg string) bool {
	return strings.HasPrefix(arg, "--preset=") ||
		strings.HasPrefix(arg, "--gate=") ||
		arg == "--worktree" ||
		strings.HasPrefix(arg, "--worktree=")
}

func authStore(cfg config.Config) (*auth.Store, error) {
	return auth.NewWithPatterns(cfg.Home, cfg.Secrets.Patterns, auth.WithBuiltinPatterns(cfg.Secrets.Builtin))
}

func runPull(ctx context.Context, args []string, std stdio) int {
	if len(args) != 1 {
		return usage(std, "pull <thread>")
	}
	return callRemote(ctx, std, rpc.MethodRemotePull, rpc.RemotePullParams{ThreadID: args[0]})
}

func runRunner(ctx context.Context, args []string, std stdio) int {
	if len(args) == 0 || args[0] != "gc" || len(args) > 2 || (len(args) == 2 && args[1] != "--yes") {
		return usage(std, "runner gc [--yes]")
	}
	return callRemote(ctx, std, rpc.MethodRemoteGC, rpc.RemoteGCParams{Yes: len(args) == 2})
}

func callRemote(ctx context.Context, std stdio, method string, params any) int {
	cfg, err := loadConfig()
	if err != nil {
		return fail(std, 1, err)
	}
	session, err := openSession(cfg, std)
	if err != nil {
		return fail(std, 1, err)
	}
	defer func() { _ = session.Close() }()
	conn, err := connect(ctx, session)
	if err != nil {
		return fail(std, 1, err)
	}
	client := rpc.Dial(ctx, conn, quietClient{})
	defer func() { _ = client.Close() }()
	var initialized rpc.InitializeResult
	if err := client.Initialize(ctx, rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: binary, Version: config.Version()}}, &initialized); err != nil {
		return fail(std, 1, err)
	}
	var result rpc.CommandResult
	if err := client.Call(ctx, method, params, &result); err != nil {
		return fail(std, 1, err)
	}
	fmt.Fprint(std.out, result.Output)
	return result.ExitCode
}

type quietClient struct{}

func (quietClient) Notification(string, jsontext.Value) {}

func (quietClient) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, errors.New("this command answers no server requests")
}
