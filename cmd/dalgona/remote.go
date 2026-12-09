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

func splitMachineFlags(args []string) (machineSelection, []string, error) {
	var selection machineSelection
	var remoteSet bool
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if value, ok := strings.CutPrefix(args[i], "--remote="); ok {
			selection.remote, remoteSet = value, true
			continue
		}
		if args[i] == "--remote" {
			if i+1 == len(args) {
				return machineSelection{}, nil, errors.New("--remote needs a name")
			}
			selection.remote, remoteSet = args[i+1], true
			i++
			continue
		}
		if args[i] == "--local" && len(rest) == 0 {
			selection.local = true
			continue
		}
		rest = append(rest, args[i])
	}
	if selection.local && remoteSet {
		return machineSelection{}, nil, errors.New("--local cannot be combined with --remote")
	}
	return selection, rest, nil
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
