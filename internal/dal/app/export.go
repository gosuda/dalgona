package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
)

type exportRequest struct {
	format   string
	threadID string
}

func (env CLIEnv) export(ctx context.Context, args []string) error {
	req, err := env.parseExport(args)
	if err != nil {
		return err
	}
	if req.format == "context" && env.Dial == nil {
		fmt.Fprintln(env.Stderr, "export: format context needs the daemon")
		return errUsage
	}
	if env.Remote == "" && env.Dial == nil && env.Home != "" {
		return ExportJournalThread(env.Home, req.threadID, req.format, env.Stdout)
	}
	if env.Dial == nil {
		return errors.New("export: no journal home or daemon connection configured")
	}
	return env.exportFromDaemon(ctx, req)
}

func (env CLIEnv) exportFromDaemon(ctx context.Context, req exportRequest) error {
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	if req.format == "context" {
		var result rpc.ThreadExportResult
		params := rpc.ThreadExportParams{ThreadID: req.threadID, Format: req.format}
		if err := session.client.Call(ctx, rpc.MethodThreadExport, params, &result); err != nil {
			return err
		}
		_, err := io.WriteString(env.Stdout, result.Content)
		return err
	}
	var read rpc.ThreadReadResponse
	params := rpc.ThreadReadParams{ThreadID: req.threadID, IncludeTurns: true}
	if err := session.client.Call(ctx, "thread/read", params, &read); err != nil {
		return err
	}
	return ExportThread(env.Stdout, read.Thread, req.format)
}

func (env CLIEnv) parseExport(args []string) (exportRequest, error) {
	req := exportRequest{format: "markdown"}
	flagArgs, positional := splitExportArgs(args)
	fs := flag.NewFlagSet(string(env.Product)+" export", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.StringVar(&req.format, "format", "markdown", "output format: markdown, json or context")
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return req, err
		}
		return req, errUsage
	}
	if len(positional) != 1 || !validExportFormat(req.format) {
		fmt.Fprintf(env.Stderr, "usage: %s export [--format markdown|json|context] <thread-id>\n", env.Product)
		return req, errUsage
	}
	req.threadID = positional[0]
	return req, nil
}

func splitExportArgs(args []string) ([]string, []string) {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--format" || arg == "-format" {
			flagArgs = append(flagArgs, arg)
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			continue
		}
		positional = append(positional, arg)
	}
	return flagArgs, positional
}

func validExportFormat(format string) bool {
	return format == "markdown" || format == "json" || format == "context"
}

func ExportThread(w io.Writer, thread rpc.Thread, format string) error {
	content, _, err := rpcserver.RenderThreadExport(thread, format)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}

func ExportJournalThread(home, threadID, format string, w io.Writer) error {
	store, err := journal.OpenShared(home)
	if err != nil {
		return fmt.Errorf("export open journal: %w", err)
	}
	defer func() { _ = store.Close() }()
	thread, err := rpcserver.ProjectJournalThread(store, threadID)
	if err != nil {
		return err
	}
	return ExportThread(w, thread, format)
}

func ResolvePresetModel(product config.Product, home, cwd, presetName string) (string, error) {
	if presetName == "" {
		return "", nil
	}
	var cfg config.Config
	var authenticated []string
	if home != "" {
		loaded, err := config.LoadWithHome(product, home, cwd, config.Flags{Preset: presetName})
		if err != nil {
			return "", err
		}
		cfg = loaded
		if store, loadErr := auth.Load(home); loadErr == nil {
			authenticated = authenticatedProvidersOf(store)
		}
	} else {
		authenticated = auth.EnvAuthenticatedProviders()
	}
	spec, ok := cfg.LookupPreset(presetName, authenticated...)
	if !ok {
		return "", fmt.Errorf("preset %q is not defined", presetName)
	}
	return spec.Default, nil
}

func prepareWorktree(ctx context.Context, cwd string) (string, error) {
	topOut, err := exec.CommandContext(ctx, "git", "-C", cwd, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("--worktree requires a git repository")
	}
	root := strings.TrimSpace(string(topOut))
	baseDir := filepath.Join(root, ".outline", "worktree")
	if mkErr := os.MkdirAll(baseDir, 0o700); mkErr != nil {
		return "", fmt.Errorf("worktree directory: %w", mkErr)
	}
	wtDir, err := os.MkdirTemp(baseDir, "thread-*")
	if err != nil {
		return "", fmt.Errorf("allocate worktree path: %w", err)
	}
	if rmErr := os.Remove(wtDir); rmErr != nil {
		return "", fmt.Errorf("prepare worktree path: %w", rmErr)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", root, "worktree", "add", "--detach", wtDir, "HEAD")
	if out, addErr := cmd.CombinedOutput(); addErr != nil {
		return "", fmt.Errorf("git worktree add: %w: %s", addErr, strings.TrimSpace(string(out)))
	}
	return wtDir, nil
}
