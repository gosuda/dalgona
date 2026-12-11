package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type recipeRunner struct {
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	topology *topologyTracker
	postbox  func() *orchestrate.Postbox
	log      *slog.Logger
	worker   func(thread *agent.Thread, runID string) orchestrate.WorkerFunc
}

type recipeLaunch struct {
	thread      *agent.Thread
	ownedThread bool
	cwd         string
	runID       string
	plan        orchestrate.CompiledPlan
}

func newRecipeRunner(topology *topologyTracker, postbox func() *orchestrate.Postbox, log *slog.Logger) *recipeRunner {
	ctx, cancel := context.WithCancel(context.Background())
	return &recipeRunner{
		ctx:      ctx,
		cancel:   cancel,
		topology: topology,
		postbox:  postbox,
		log:      log,
	}
}

func (r *recipeRunner) close() {
	r.cancel()
	r.wg.Wait()
}

func (r *recipeRunner) hook(host *agent.Host) func(context.Context, rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
	return func(ctx context.Context, params rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
		return r.start(ctx, host, params)
	}
}

type resolvedRecipeThread struct {
	thread *agent.Thread
	owned  bool
	cwd    string
}

func (r *recipeRunner) start(ctx context.Context, host *agent.Host, params rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
	target := strings.TrimSpace(params.Target)
	if target == "" {
		return rpc.RecipeRunResult{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "target is required"}
	}
	if host == nil {
		return rpc.RecipeRunResult{}, errors.New("daemon: host is required for recipe run")
	}
	resolved, err := resolveRecipeThread(ctx, host, params)
	if err != nil {
		return rpc.RecipeRunResult{}, err
	}
	plan, err := compileRecipeParams(target, resolved.cwd, params)
	if err != nil {
		if resolved.owned {
			_ = resolved.thread.Close()
		}
		return rpc.RecipeRunResult{}, err
	}
	runID := deterministicRecipeRunID(resolved.thread.ID(), params)
	r.topology.record(resolved.thread.ID(), plan.TopologySnapshot())
	launch := recipeLaunch{
		thread:      resolved.thread,
		ownedThread: resolved.owned,
		cwd:         resolved.cwd,
		runID:       runID,
		plan:        plan,
	}
	r.wg.Go(func() { r.execute(launch) })
	return rpc.RecipeRunResult{
		RunID:    runID,
		ThreadID: resolved.thread.ID(),
		Target:   target,
		Status:   rpc.RecipeRunStatusStarted,
	}, nil
}

func (r *recipeRunner) execute(launch recipeLaunch) {
	if launch.ownedThread {
		defer func() { _ = launch.thread.Close() }()
	}
	var postbox *orchestrate.Postbox
	if r.postbox != nil {
		postbox = r.postbox()
	}
	spec := orchestrate.RunSpec{
		RepoDir:         launch.cwd,
		SharedWorkspace: !isGitWorkspace(launch.cwd),
		Worker:          r.nodeWorker(launch.thread, launch.runID),
		Postbox:         postbox,
		OnSnapshot: func(snap orchestrate.TopologySnapshot) {
			r.topology.record(launch.thread.ID(), snap)
		},
	}
	res, err := orchestrate.Run(r.ctx, launch.plan, spec)
	if len(res.Snapshot.Nodes) > 0 {
		r.topology.record(launch.thread.ID(), res.Snapshot)
	}
	if err != nil && r.log != nil {
		r.log.Warn("daemon: recipe run failed", "thread", launch.thread.ID(), "run", launch.runID, "recipe", launch.plan.Recipe, "error", err)
	}
}

func (r *recipeRunner) nodeWorker(thread *agent.Thread, runID string) orchestrate.WorkerFunc {
	if r.worker != nil {
		return r.worker(thread, runID)
	}
	return func(ctx context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
		callID := runID + ":" + in.Node.ID
		req := agent.TaskRequest{
			Prompt:    in.Prompt,
			Model:     in.Node.Role,
			EditStyle: in.Node.EditStyle,
		}
		text, err := scripthost.SuperviseYield(ctx, thread, callID, req)
		if err != nil {
			return orchestrate.WorkerOutput{}, err
		}
		return orchestrate.WorkerOutput{Text: text}, nil
	}
}

func resolveRecipeThread(ctx context.Context, host *agent.Host, params rpc.RecipeRunParams) (resolvedRecipeThread, error) {
	if params.ThreadID != "" {
		thread, err := host.Resume(ctx, params.ThreadID)
		if err != nil {
			return resolvedRecipeThread{}, err
		}
		cwd := strings.TrimSpace(params.Cwd)
		if cwd == "" {
			cwd = lookupThreadCwd(host, params.ThreadID)
		}
		return resolvedRecipeThread{thread: thread, owned: false, cwd: cwd}, nil
	}
	cwd := strings.TrimSpace(params.Cwd)
	if cwd == "" {
		return resolvedRecipeThread{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "cwd is required when threadId is empty"}
	}
	thread, err := host.Start(ctx, agent.ThreadSpec{Cwd: cwd})
	if err != nil {
		return resolvedRecipeThread{}, err
	}
	return resolvedRecipeThread{thread: thread, owned: true, cwd: cwd}, nil
}

func lookupThreadCwd(host *agent.Host, threadID string) string {
	for _, info := range host.AllThreads() {
		if info.ID == threadID {
			return info.Cwd
		}
	}
	return ""
}

func compileRecipeParams(target, cwd string, params rpc.RecipeRunParams) (orchestrate.CompiledPlan, error) {
	extra, err := decodeRecipeArgs(params.Args)
	if err != nil {
		return orchestrate.CompiledPlan{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: err.Error()}
	}
	input := orchestrate.CompileInput{
		Goal:      strings.TrimSpace(params.Prompt),
		ExtraArgs: extra,
	}
	if slices.Contains(orchestrate.BuiltinRecipes(), target) {
		input.Recipe = target
		return orchestrate.Compile(input)
	}
	src, name, err := readConfinedRecipeFile(cwd, target)
	if err != nil {
		return orchestrate.CompiledPlan{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: err.Error()}
	}
	input.Recipe = name
	input.Source = src
	return orchestrate.Compile(input)
}

func decodeRecipeArgs(raw jsontext.Value) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("invalid recipe args: %w", err)
	}
	return out, nil
}

func readConfinedRecipeFile(workspace, target string) ([]byte, string, error) {
	if !strings.HasSuffix(target, ".star") {
		return nil, "", fmt.Errorf("recipe target %q must be a builtin recipe or .star file", target)
	}
	if strings.TrimSpace(workspace) == "" {
		return nil, "", errors.New("workspace cwd is required for .star recipes")
	}
	realTarget, err := confineStarPath(workspace, target)
	if err != nil {
		return nil, "", err
	}
	info, err := os.Stat(realTarget)
	if err != nil {
		return nil, "", fmt.Errorf("stat recipe %q: %w", target, err)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("recipe target %q is a directory", target)
	}
	src, err := os.ReadFile(realTarget)
	if err != nil {
		return nil, "", fmt.Errorf("read recipe %q: %w", target, err)
	}
	return src, strings.TrimSuffix(filepath.Base(realTarget), ".star"), nil
}

func confineStarPath(workspace, target string) (string, error) {
	absRoot, err := filepath.Abs(workspace)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace symlinks: %w", err)
	}
	candidate := filepath.Join(absRoot, target)
	if filepath.IsAbs(target) {
		candidate = filepath.Clean(target)
	}
	if !isWithinRoot(absRoot, candidate) {
		return "", fmt.Errorf("recipe path %q escapes workspace", target)
	}
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve recipe %q: %w", target, err)
	}
	if !isWithinRoot(realRoot, realTarget) {
		return "", fmt.Errorf("recipe path %q escapes workspace via symlink", target)
	}
	return realTarget, nil
}

func isWithinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func deterministicRecipeRunID(threadID string, params rpc.RecipeRunParams) string {
	h := sha256.New()
	_, _ = h.Write([]byte(threadID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(params.Target)))
	_, _ = h.Write([]byte{0})
	if params.OperationID != "" {
		_, _ = h.Write([]byte("op:"))
		_, _ = h.Write([]byte(params.OperationID))
	} else {
		_, _ = h.Write([]byte(strings.TrimSpace(params.Prompt)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(params.Args)
	}
	return "recipe-" + hex.EncodeToString(h.Sum(nil)[:8])
}

func isGitWorkspace(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}
