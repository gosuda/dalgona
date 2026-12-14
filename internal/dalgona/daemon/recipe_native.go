package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/fsutil"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type recipeRunner struct {
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	wg       sync.WaitGroup
	topology *topologyTracker
	postbox  func() *orchestrate.Postbox
	log      *slog.Logger
	worker   func(thread *agent.Thread, runID string) orchestrate.WorkerFunc
}

type recipeLaunch struct {
	thread *agent.Thread
	cwd    string
	runID  string
	args   jsontext.Value
	plan   scripthost.CompiledPlan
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
	r.mu.Lock()
	r.closed = true
	r.cancel()
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *recipeRunner) isClosed() bool {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	return closed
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
	if r.isClosed() {
		return rpc.RecipeRunResult{}, errors.New("daemon: recipe runner closed")
	}
	resolved, err := resolveRecipeThread(ctx, host, params)
	if err != nil {
		return rpc.RecipeRunResult{}, err
	}
	plan, err := compileRecipeParams(target, resolved.cwd, params)
	if err == nil {
		err = requireWritableRecipeWorkspace(plan.Graph, resolved.cwd)
	}
	if err != nil {
		closeOwnedThread(resolved)
		return rpc.RecipeRunResult{}, err
	}
	runID := nextRecipeRunID(resolved.thread.ID(), target, params.OperationID)
	if err := r.launch(resolved, plan, runID, params.Args); err != nil {
		return rpc.RecipeRunResult{}, err
	}
	return rpc.RecipeRunResult{
		RunID:    runID,
		ThreadID: resolved.thread.ID(),
		Target:   target,
		Status:   rpc.RecipeRunStatusStarted,
	}, nil
}

func closeOwnedThread(resolved resolvedRecipeThread) {
	if resolved.owned {
		_ = resolved.thread.Close()
	}
}

func (r *recipeRunner) launch(resolved resolvedRecipeThread, plan scripthost.CompiledPlan, runID string, args jsontext.Value) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		closeOwnedThread(resolved)
		return errors.New("daemon: recipe runner closed")
	}
	r.wg.Add(1)
	r.mu.Unlock()
	r.topology.record(resolved.thread.ID(), plan.TopologySnapshot())
	launch := recipeLaunch{
		thread: resolved.thread,
		cwd:    resolved.cwd,
		runID:  runID,
		args:   args,
		plan:   plan,
	}
	go func() {
		defer r.wg.Done()
		r.execute(launch)
	}()
	return nil
}

func (r *recipeRunner) execute(launch recipeLaunch) {
	var postbox *orchestrate.Postbox
	if r.postbox != nil {
		postbox = r.postbox()
	}
	spec := orchestrate.RunSpec{
		RunID:       launch.runID,
		RepoDir:     launch.cwd,
		AllowNonGit: true,
		Worker:      r.nodeWorker(launch.thread, launch.runID),
		Postbox:     postbox,
		OnSnapshot: func(snap agent.TopologySnapshot) {
			r.topology.record(launch.thread.ID(), snap)
		},
	}
	res, err := r.runRecipeOnThread(r.ctx, launch, spec)
	snap := res.Snapshot
	if err != nil && len(snap.Nodes) == 0 {
		snap = failedRecipeSnapshot(launch.plan)
	}
	if len(snap.Nodes) > 0 {
		r.topology.record(launch.thread.ID(), snap)
	}
	if err != nil && r.log != nil {
		r.log.Warn("daemon: recipe run failed", "thread", launch.thread.ID(), "run", launch.runID, "recipe", launch.plan.Recipe, "error", err)
	}
}

func failedRecipeSnapshot(plan scripthost.CompiledPlan) agent.TopologySnapshot {
	snap := plan.TopologySnapshot()
	for i := range snap.Nodes {
		snap.Nodes[i].State = "failed"
	}
	snap.ActiveCount, snap.DoneCount, snap.FailedCount = agent.CountTopologyNodes(snap.Nodes)
	snap.D2Source = agent.RenderTopologyD2(snap)
	return snap
}

func (r *recipeRunner) runRecipeOnThread(ctx context.Context, launch recipeLaunch, spec orchestrate.RunSpec) (orchestrate.RunResult, error) {
	entry := cmp.Or(launch.plan.Recipe, "graph")
	source, err := json.Marshal(launch.plan)
	if err != nil {
		return orchestrate.RunResult{}, fmt.Errorf("daemon: encode recipe plan: %w", err)
	}
	var res orchestrate.RunResult
	err = launch.thread.RunExternalTurn(ctx, "run "+entry, func(turnCtx context.Context) error {
		var runErr error
		res, runErr = r.runRecipeScript(turnCtx, launch, source, spec)
		return runErr
	})
	return res, err
}

func (r *recipeRunner) runRecipeScript(ctx context.Context, launch recipeLaunch, source []byte, spec orchestrate.RunSpec) (orchestrate.RunResult, error) {
	fx := scripthost.NewEffects(launch.thread, scripthost.Config{Logger: r.log})
	start, cached, err := fx.Started(script.RunStart{
		ID:     launch.runID,
		Source: source,
		Entry:  cmp.Or(launch.plan.Recipe, "graph"),
		Args:   orNullJSON(launch.args),
		Seed:   script.NewSeed(),
	})
	if err != nil {
		return orchestrate.RunResult{}, err
	}
	if cached != nil {
		return decodeCachedRecipeResult(*cached)
	}
	res, runErr := orchestrate.Run(ctx, launch.plan, spec)
	compErr := fx.Completed(start.ID, recipeScriptOutcome(res, runErr))
	return res, errors.Join(runErr, compErr)
}

func orNullJSON(raw jsontext.Value) jsontext.Value {
	if len(raw) == 0 {
		return jsontext.Value("null")
	}
	return raw
}

func recipeScriptOutcome(res orchestrate.RunResult, runErr error) script.Outcome {
	if runErr != nil {
		return script.Outcome{
			Status: script.StatusFailed,
			Error:  script.Failure{Message: runErr.Error()},
		}
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return script.Outcome{
			Status: script.StatusFailed,
			Error:  script.Failure{Message: err.Error()},
		}
	}
	return script.Outcome{
		Status: script.StatusCompleted,
		Value:  jsontext.Value(encoded),
	}
}

func decodeCachedRecipeResult(outcome script.Outcome) (orchestrate.RunResult, error) {
	if outcome.Status != script.StatusCompleted {
		return orchestrate.RunResult{}, errors.New(cmp.Or(outcome.Error.Message, string(outcome.Status)))
	}
	var res orchestrate.RunResult
	if err := json.Unmarshal(outcome.Value, &res); err != nil {
		return orchestrate.RunResult{}, fmt.Errorf("daemon: decode cached recipe result: %w", err)
	}
	return res, nil
}

func (r *recipeRunner) nodeWorker(thread *agent.Thread, runID string) orchestrate.WorkerFunc {
	if r.worker != nil {
		return r.worker(thread, runID)
	}
	return func(ctx context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
		callID := runID + "/" + in.Node.ID
		var registeredChildID string
		defer func() {
			if in.Postbox != nil && registeredChildID != "" {
				in.Postbox.Unregister(registeredChildID)
			}
		}()
		req := agent.TaskRequest{
			Prompt:    in.Prompt,
			Cwd:       in.Workspace,
			Model:     in.Node.Role,
			EditStyle: in.Node.EditStyle,
			ReadOnly:  len(in.Node.Writes) == 0,
			OnChildCreated: func(childID string) {
				if in.Postbox == nil {
					return
				}
				registeredChildID = childID
				if regErr := in.Postbox.Register(ctx, orchestrate.PostboxEndpoint{
					ThreadID:  childID,
					SessionID: thread.ID(),
					RunID:     cmp.Or(in.RunID, runID),
					AgentID:   in.Node.ID,
					State:     orchestrate.StateRunning,
				}); regErr != nil && r.log != nil {
					r.log.Warn("daemon: postbox register failed", "thread", childID, "node", in.Node.ID, "error", regErr)
				}
			},
		}
		text, err := scripthost.SuperviseYield(ctx, thread, callID, req, in.Node)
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

func requireWritableRecipeWorkspace(graph scripthost.Graph, cwd string) error {
	writes := slices.ContainsFunc(graph.Nodes, func(n scripthost.Node) bool { return len(n.Writes) > 0 })
	if !writes {
		return nil
	}
	err := scripthost.ErrNotGitRepo
	if cwd != "" {
		_, err = scripthost.ResolveRecipeWorkspace(cwd)
	}
	if errors.Is(err, scripthost.ErrNotGitRepo) {
		return &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: fmt.Sprintf("%v: writing recipe nodes need a git workspace (cwd %q)", scripthost.ErrNotGitRepo, cwd)}
	}
	return err
}

func compileRecipeParams(target, cwd string, params rpc.RecipeRunParams) (scripthost.CompiledPlan, error) {
	extra, err := decodeRecipeArgs(params.Args)
	if err != nil {
		return scripthost.CompiledPlan{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: err.Error()}
	}
	input := scripthost.CompileInput{
		Goal:      strings.TrimSpace(params.Prompt),
		ExtraArgs: extra,
	}
	if slices.Contains(scripthost.BuiltinRecipes(), target) {
		input.Recipe = target
		return scripthost.Compile(input)
	}
	src, name, err := readConfinedRecipeFile(cwd, target)
	if err != nil {
		return scripthost.CompiledPlan{}, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: err.Error()}
	}
	input.Recipe = name
	input.Source = src
	return scripthost.Compile(input)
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
	realRoot, relPath, err := confineStarPath(workspace, target)
	if err != nil {
		return nil, "", err
	}
	return readPinnedStarFile(realRoot, relPath, target)
}

func readPinnedStarFile(realRoot, relPath, target string) ([]byte, string, error) {
	file, err := fsutil.OpenPinned(realRoot, relPath)
	if err != nil {
		return nil, "", fmt.Errorf("open recipe %q: %w", target, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("stat recipe %q: %w", target, err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("recipe target %q is not a regular file", target)
	}
	src, err := io.ReadAll(file)
	if err != nil {
		return nil, "", fmt.Errorf("read recipe %q: %w", target, err)
	}
	name := strings.TrimSuffix(filepath.Base(relPath), ".star")
	return src, cmp.Or(name, "recipe"), nil
}

func confineStarPath(workspace, target string) (string, string, error) {
	absRoot, err := filepath.Abs(workspace)
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace symlinks: %w", err)
	}
	relPath, err := starRelativePath(absRoot, realRoot, target)
	if err != nil {
		return "", "", err
	}
	return realRoot, relPath, nil
}

func starRelativePath(absRoot, realRoot, target string) (string, error) {
	if !filepath.IsAbs(target) {
		clean, err := fsutil.CleanRelative(target)
		if err != nil || clean == "." {
			return "", fmt.Errorf("recipe path %q escapes workspace", target)
		}
		return clean, nil
	}
	cleanTarget := filepath.Clean(target)
	if rel, ok := relativeUnderRoot(realRoot, cleanTarget); ok {
		return rel, nil
	}
	if rel, ok := relativeUnderRoot(absRoot, cleanTarget); ok {
		return rel, nil
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(cleanTarget)); err == nil {
		if rel, ok := relativeUnderRoot(realRoot, filepath.Join(parent, filepath.Base(cleanTarget))); ok {
			return rel, nil
		}
	}
	return "", fmt.Errorf("recipe path %q escapes workspace", target)
}

func relativeUnderRoot(root, cleanTarget string) (string, bool) {
	if !isWithinRoot(root, cleanTarget) {
		return "", false
	}
	rel, err := filepath.Rel(root, cleanTarget)
	if err != nil || rel == "." {
		return "", false
	}
	clean, err := fsutil.CleanRelative(rel)
	if err != nil || clean == "." {
		return "", false
	}
	return clean, true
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

func nextRecipeRunID(threadID, target, operationID string) string {
	if operationID == "" {
		return "recipe-" + rand.Text()
	}
	h := sha256.New()
	_, _ = h.Write([]byte(threadID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(target))
	_, _ = h.Write([]byte("\x00op:"))
	_, _ = h.Write([]byte(operationID))
	return "recipe-" + hex.EncodeToString(h.Sum(nil)[:8])
}
