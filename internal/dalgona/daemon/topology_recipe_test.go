package daemon

import (
	"context"
	"encoding/json/jsontext"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
	model "github.com/gosuda/dalgona/llm"
)

func TestTopologyTrackerSubscribeFanOutUnsubscribeAndLockFree(t *testing.T) {
	t.Parallel()
	tracker := newTopologyTracker()
	var (
		mu       sync.Mutex
		gotA     []rpc.TopologyUpdatedNotification
		gotB     []rpc.TopologyUpdatedNotification
		gotOther []rpc.TopologyUpdatedNotification
	)
	var unsubB func()
	unsubA := tracker.Subscribe("t1", func(note rpc.TopologyUpdatedNotification) {
		if _, ok := tracker.lookup("t1"); !ok && note.Recipe != "" {
			t.Errorf("lookup failed inside callback for %+v", note)
		}
		mu.Lock()
		gotA = append(gotA, note)
		mu.Unlock()
	})
	unsubB = tracker.Subscribe("t1", func(note rpc.TopologyUpdatedNotification) {
		mu.Lock()
		gotB = append(gotB, note)
		mu.Unlock()
		unsubB()
	})
	unsubOther := tracker.Subscribe("t2", func(note rpc.TopologyUpdatedNotification) {
		mu.Lock()
		gotOther = append(gotOther, note)
		mu.Unlock()
	})
	defer unsubA()
	defer unsubOther()

	publishTopologySequence(tracker, "t1")
	unsubB()

	mu.Lock()
	defer mu.Unlock()
	assertTopologyFanOut(t, gotA, gotB, gotOther)
}

func publishTopologySequence(tracker *topologyTracker, threadID string) {
	tracker.record(threadID, agent.TopologySnapshot{
		Recipe:      "boost",
		ActiveCount: 1,
		Nodes:       []agent.TopologyNode{{ID: "n1", Label: "n1", Role: "explorer", State: "running"}},
	})
	tracker.record(threadID, agent.TopologySnapshot{
		Recipe:    "boost",
		DoneCount: 1,
		Nodes:     []agent.TopologyNode{{ID: "n1", Label: "n1", Role: "explorer", State: "done"}},
	})
	tracker.clear(threadID)
}

func assertTopologyFanOut(t *testing.T, gotA, gotB, gotOther []rpc.TopologyUpdatedNotification) {
	t.Helper()
	if len(gotA) != 3 {
		t.Fatalf("subscriber A received %d notifications, want 3: %+v", len(gotA), gotA)
	}
	if gotA[0].ThreadID != "t1" || gotA[0].ActiveCount != 1 {
		t.Fatalf("subscriber A[0] = %+v, want t1 activeCount=1", gotA[0])
	}
	if gotA[1].DoneCount != 1 || len(gotA[2].Nodes) != 0 {
		t.Fatalf("subscriber A sequence = %+v", gotA)
	}
	if len(gotB) != 1 {
		t.Fatalf("subscriber B received %d notifications after self-unsubscribe, want 1", len(gotB))
	}
	if len(gotOther) != 0 {
		t.Fatalf("subscriber on t2 received %d notifications, want 0", len(gotOther))
	}
}

func TestTopologyTrackerSubscribeConcurrentRace(t *testing.T) {
	t.Parallel()
	tracker := newTopologyTracker()
	var count atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 25 {
				unsub := tracker.Subscribe("race-thread", func(rpc.TopologyUpdatedNotification) {
					count.Add(1)
					_, _ = tracker.lookup("race-thread")
				})
				tracker.record("race-thread", agent.TopologySnapshot{
					Recipe:      "swarm",
					ActiveCount: i % 3,
					Nodes:       []agent.TopologyNode{{ID: "a", Label: "a", State: "running"}},
				})
				unsub()
			}
		})
	}
	wg.Wait()
	if count.Load() == 0 {
		t.Fatal("expected concurrent subscriber callbacks to fire")
	}
}

func newTestRecipeHost(t *testing.T) (*agent.Host, *Native) {
	t.Helper()
	home, userHome := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Logger:    slog.New(slog.DiscardHandler),
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatalf("app.NewHost: %v", err)
	}
	native := NewNative(NativeOptions{
		Home:           home,
		Batteries:      batteries,
		Logger:         slog.New(slog.DiscardHandler),
		LoopbackAuth:   true,
		HomeOverridden: true,
	})
	t.Cleanup(func() {
		_ = native.Close()
		_ = closeHost()
	})
	return host, native
}

func TestRecipeRunHookWorkspaceConfinement(t *testing.T) {
	host, native := newTestRecipeHost(t)
	workspace := t.TempDir()
	outside := t.TempDir()
	outsideStar := filepath.Join(outside, "escape.star")
	recipeBody := `plan = {"recipe": "custom", "nodes": [{"id": "a", "prompt": "hi"}]}`
	if err := os.WriteFile(outsideStar, []byte(recipeBody), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkStar := filepath.Join(workspace, "link.star")
	if err := os.Symlink(outsideStar, symlinkStar); err != nil {
		t.Fatal(err)
	}
	dirStar := filepath.Join(workspace, "dir.star")
	if err := os.Mkdir(dirStar, 0o700); err != nil {
		t.Fatal(err)
	}
	nonStar := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(nonStar, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	hook := native.RecipeRunHook(host)
	rejected := []struct {
		name   string
		target string
	}{
		{name: "empty", target: ""},
		{name: "parent-traversal", target: filepath.Join("..", filepath.Base(outside), "escape.star")},
		{name: "absolute-outside", target: outsideStar},
		{name: "symlink-escape", target: "link.star"},
		{name: "directory-star", target: "dir.star"},
		{name: "non-star", target: "notes.txt"},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			_, err := hook(t.Context(), rpc.RecipeRunParams{Target: tc.target, Cwd: workspace})
			if err == nil {
				t.Fatalf("expected RecipeRunHook to reject %q", tc.target)
			}
		})
	}
}

func TestRecipeRunHookDeterministicIDAndLiveTopology(t *testing.T) {
	host, native := newTestRecipeHost(t)
	workspace := t.TempDir()
	writeTwoNodeRecipeFile(t, filepath.Join(workspace, "two.star"))
	native.recipes.worker = stubRecipeWorker()

	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: workspace})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = thread.Close() })

	opts := registeredServeOptions(t, native, host)
	doneCh := make(chan rpc.TopologyUpdatedNotification, 16)
	unsub := opts.TopologySubscribe(thread.ID(), func(note rpc.TopologyUpdatedNotification) {
		doneCh <- note
	})
	defer unsub()

	params := rpc.RecipeRunParams{
		ThreadID:    thread.ID(),
		Target:      "two.star",
		Prompt:      "audit cache",
		OperationID: "op-deterministic-1",
	}
	res, err := opts.RecipeRunHook(t.Context(), params)
	if err != nil {
		t.Fatalf("RecipeRunHook: %v", err)
	}
	if !strings.HasPrefix(res.RunID, "recipe-") || res.ThreadID != thread.ID() || res.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("RecipeRunResult = %+v, want recipe run started on thread %q", res, thread.ID())
	}
	waitForRecipeTopologyDone(t, doneCh)
	native.recipes.wg.Wait()
	retry, err := opts.RecipeRunHook(t.Context(), params)
	if err != nil {
		t.Fatalf("RecipeRunHook retry: %v", err)
	}
	native.recipes.wg.Wait()
	if retry.RunID != res.RunID {
		t.Fatalf("retry of operation %q changed run ID from %q to %q", params.OperationID, res.RunID, retry.RunID)
	}
}

func TestRecipeRunHookWithoutOperationIDStartsFreshChildren(t *testing.T) {
	t.Parallel()
	host := newYieldTestHost(t)
	workspace := t.TempDir()
	const source = `plan = {"recipe": "check", "nodes": [{"id": "inspect", "prompt": "check"}]}`
	if err := os.WriteFile(filepath.Join(workspace, "check.star"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: workspace})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })
	recipes := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(recipes.close)
	hook := recipes.hook(host)
	params := rpc.RecipeRunParams{ThreadID: parent.ID(), Target: "check.star", Prompt: "audit cache", Args: jsontext.Value(`{"limit":1}`)}

	var runs [2]string
	for i := range runs {
		res, err := hook(t.Context(), params)
		if err != nil {
			t.Fatalf("RecipeRunHook: %v", err)
		}
		recipes.wg.Wait()
		runs[i] = res.RunID
	}
	if runs[0] == runs[1] {
		t.Errorf("identical requests without operationId reused run %q", runs[0])
	}
	children := childThreadIDs(host, parent.ID())
	if len(children) != 2 || children[0] == children[1] {
		t.Fatalf("runs %q spawned children %q, want two distinct children", runs, children)
	}
}

func writeTwoNodeRecipeFile(t *testing.T, path string) {
	t.Helper()
	recipeSrc := `
def build(spec):
    return {
        "recipe": "two",
        "nodes": [
            {"id": "plan", "role": "explorer", "prompt": spec.get("goal", "go")},
            {"id": "verify", "role": "reviewer", "prompt": "check", "needs": ["plan"]},
        ],
    }
`
	if err := os.WriteFile(path, []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func stubRecipeWorker() func(*agent.Thread, string) orchestrate.WorkerFunc {
	return func(_ *agent.Thread, _ string) orchestrate.WorkerFunc {
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{Text: "ok:" + in.Node.ID, Model: "test-model"}, nil
		}
	}
}

func registeredServeOptions(t *testing.T, native *Native, host *agent.Host) rpcserver.ServeOptions {
	t.Helper()
	var opts rpcserver.ServeOptions
	native.Register(host, &opts)
	if opts.TopologySubscribe == nil {
		t.Fatal("native.Register did not wire TopologySubscribe")
	}
	if opts.RecipeRunHook == nil {
		t.Fatal("native.Register did not wire RecipeRunHook")
	}
	return opts
}

func waitForRecipeTopologyDone(t *testing.T, ch <-chan rpc.TopologyUpdatedNotification) {
	t.Helper()
	var seen []rpc.TopologyUpdatedNotification
	deadline := time.After(5 * time.Second)
	for {
		select {
		case note := <-ch:
			seen = append(seen, note)
			if note.DoneCount == 2 && note.ActiveCount == 0 {
				assertSawActiveWave(t, seen)
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for recipe completion; seen=%+v", seen)
		}
	}
}

func assertSawActiveWave(t *testing.T, seen []rpc.TopologyUpdatedNotification) {
	t.Helper()
	if !slices.ContainsFunc(seen, func(n rpc.TopologyUpdatedNotification) bool { return n.ActiveCount > 0 }) {
		t.Fatalf("never observed active wave snapshot: %+v", seen)
	}
}

type yieldModelProvider struct{}

func (yieldModelProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test"}}, nil
}

func (yieldModelProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
	stream := model.NewEventStream(ctx, 4)
	stream.Emit(model.ToolCall{
		ID:   "y1",
		Name: "yield",
		Args: jsontext.Value(`{"data":"done"}`),
	})
	stream.Emit(model.Done{StopReason: "tool_calls"})
	stream.Finish(nil)
	return stream, nil
}

func newYieldTestHost(t *testing.T) *agent.Host {
	t.Helper()
	store, err := journal.Open(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatalf("journal.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	host, err := agent.NewHost(agent.HostConfig{
		Journal: store,
		Config: config.Config{
			Product:  config.ProductDalgona,
			Model:    "openai/gpt-test",
			Approval: config.ApprovalYolo,
			Sandbox:  config.SandboxConfig{Mode: config.SandboxOff},
		},
		Product: config.ProductDalgona,
		Logger:  slog.New(slog.DiscardHandler),
		Providers: func(agent.RetryFunc) (*model.Registry, error) {
			reg := model.NewRegistry()
			return reg, reg.Register("openai", yieldModelProvider{})
		},
		Tools: func(context.Context, string, string) ([]tool.Tool, error) { return nil, nil },
		Runner: func(_ context.Context, _, _ string) (runner.Runner, error) {
			return runner.NewLocal(t.TempDir())
		},
	})
	if err != nil {
		t.Fatalf("agent.NewHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host
}

func TestRecipeNodeWorkerPropagatesWorkspaceToChildCwd(t *testing.T) {
	t.Parallel()
	host := newYieldTestHost(t)
	repoDir, wtDir := t.TempDir(), t.TempDir()
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: repoDir})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	recipes := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(recipes.close)
	worker := recipes.nodeWorker(parent, "recipe-cwd-test")
	var out orchestrate.WorkerOutput
	err = parent.RunExternalTurn(t.Context(), "run custom", func(turnCtx context.Context) error {
		fx := scripthost.NewEffects(parent, scripthost.Config{Logger: slog.New(slog.DiscardHandler)})
		if _, _, startErr := fx.Started(script.RunStart{ID: "recipe-cwd-test", Entry: "custom", Source: []byte("{}"), Args: jsontext.Value("null")}); startErr != nil {
			return startErr
		}
		var workErr error
		out, workErr = worker(turnCtx, orchestrate.WorkerInput{
			Node:      scripthost.Node{ID: "impl", Prompt: "edit in worktree", Schema: jsontext.Value(`{"type":"string"}`)},
			Prompt:    "edit in worktree",
			Workspace: wtDir,
		})
		compErr := fx.Completed("recipe-cwd-test", script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value("null")})
		if workErr != nil {
			return workErr
		}
		return compErr
	})
	if err != nil || out.Text != "\"done\"" {
		t.Fatalf("nodeWorker = (%+v, %v), want text=\"done\"", out, err)
	}
	child := findChildThreadInfo(t, host, parent.ID())
	if child.Cwd != wtDir || child.Cwd == repoDir {
		t.Fatalf("child Cwd = %q, want worktree %q (parent %q)", child.Cwd, wtDir, repoDir)
	}
}

func findChildThreadInfo(t *testing.T, host *agent.Host, parentID string) agent.ThreadInfo {
	t.Helper()
	for _, info := range host.AllThreads() {
		if info.Parent == parentID {
			return info
		}
	}
	t.Fatalf("no child thread spawned for parent %s", parentID)
	return agent.ThreadInfo{}
}

func childThreadIDs(host *agent.Host, parentID string) []string {
	var children []string
	for _, info := range host.AllThreads() {
		if info.Parent == parentID {
			children = append(children, info.ID)
		}
	}
	return children
}

func TestRecipeRunnerLeavesStartedThreadOpenAfterExecute(t *testing.T) {
	host, native := newTestRecipeHost(t)
	workspace := t.TempDir()
	writeTwoNodeRecipeFile(t, filepath.Join(workspace, "two.star"))
	captured := make(chan *agent.Thread, 1)
	native.recipes.worker = func(thread *agent.Thread, _ string) orchestrate.WorkerFunc {
		select {
		case captured <- thread:
		default:
		}
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{Text: "ok:" + in.Node.ID}, nil
		}
	}

	opts := registeredServeOptions(t, native, host)
	res, err := opts.RecipeRunHook(t.Context(), rpc.RecipeRunParams{
		Target:      "two.star",
		Cwd:         workspace,
		Prompt:      "stay open",
		OperationID: "op-stay-open",
	})
	if err != nil {
		t.Fatalf("RecipeRunHook: %v", err)
	}
	started := waitCapturedThread(t, captured)
	native.recipes.wg.Wait()

	select {
	case <-started.Done():
		t.Fatal("newly started recipe thread was closed after execute completed")
	default:
	}
	if _, statusErr := started.Status(); statusErr != nil {
		t.Fatalf("started.Status after execute = %v, want open thread", statusErr)
	}
	resumed, err := host.Resume(t.Context(), res.ThreadID)
	if err != nil {
		t.Fatalf("host.Resume(%s): %v", res.ThreadID, err)
	}
	if resumed != started {
		t.Fatal("host.Resume returned a fresh handle; original recipe thread did not stay open")
	}
}

func waitCapturedThread(t *testing.T, ch <-chan *agent.Thread) *agent.Thread {
	t.Helper()
	select {
	case th := <-ch:
		return th
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for recipe worker thread capture")
		return nil
	}
}

func TestRecipeRunnerConcurrentStartCloseRace(t *testing.T) {
	host, _ := newTestRecipeHost(t)
	workspace := t.TempDir()
	writeTwoNodeRecipeFile(t, filepath.Join(workspace, "two.star"))

	for range 8 {
		runner := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
		runner.worker = stubRecipeWorker()
		startGate := make(chan struct{})
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				<-startGate
				_, _ = runner.start(t.Context(), host, rpc.RecipeRunParams{
					Target: "two.star",
					Cwd:    workspace,
					Prompt: "race",
				})
			})
		}
		wg.Go(func() {
			<-startGate
			runner.close()
		})
		close(startGate)
		wg.Wait()
		if _, err := runner.start(t.Context(), host, rpc.RecipeRunParams{Target: "two.star", Cwd: workspace}); err == nil {
			t.Fatal("expected start after close to return error")
		}
	}
}

func TestRecipeReadConfinedFileSymlinkRootAndNonRegular(t *testing.T) {
	t.Parallel()
	realWS, outside := t.TempDir(), t.TempDir()
	recipeBody := `plan = {"recipe": "custom", "nodes": [{"id": "a", "prompt": "hi"}]}`
	realStar := filepath.Join(realWS, "flow.star")
	if err := os.WriteFile(realStar, []byte(recipeBody), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideStar := filepath.Join(outside, "escape.star")
	if err := os.WriteFile(outsideStar, []byte(recipeBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideStar, filepath.Join(realWS, "link.star")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(realWS, "dir.star"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkWS := filepath.Join(t.TempDir(), "ws-link")
	if err := os.Symlink(realWS, linkWS); err != nil {
		t.Fatal(err)
	}

	assertAllowedConfinedStar(t, linkWS, "flow.star", recipeBody)
	assertAllowedConfinedStar(t, linkWS, filepath.Join(linkWS, "flow.star"), recipeBody)
	assertAllowedConfinedStar(t, linkWS, filepath.Join(realWS, "flow.star"), recipeBody)
	aliasParent := filepath.Join(t.TempDir(), "alias-parent")
	if err := os.Symlink(filepath.Dir(realWS), aliasParent); err != nil {
		t.Fatal(err)
	}
	assertAllowedConfinedStar(t, linkWS, filepath.Join(aliasParent, filepath.Base(realWS), "flow.star"), recipeBody)
	assertAllowedConfinedStar(t, realWS, filepath.Join(aliasParent, filepath.Base(realWS), "flow.star"), recipeBody)

	for _, bad := range []string{"link.star", filepath.Join(linkWS, "link.star"), "dir.star", outsideStar} {
		if _, _, err := readConfinedRecipeFile(linkWS, bad); err == nil {
			t.Fatalf("readConfinedRecipeFile(%q, %q) succeeded, want error", linkWS, bad)
		}
	}
	assertConfinedRecipeRejectsFIFO(t, linkWS, realWS)
}

func assertAllowedConfinedStar(t *testing.T, workspace, target, wantBody string) {
	t.Helper()
	src, name, err := readConfinedRecipeFile(workspace, target)
	if err != nil {
		t.Fatalf("readConfinedRecipeFile(%q, %q): %v", workspace, target, err)
	}
	if name != "flow" || string(src) != wantBody {
		t.Fatalf("readConfinedRecipeFile(%q, %q) = (%q, %q), want (flow, body)", workspace, target, name, string(src))
	}
}

func assertConfinedRecipeRejectsFIFO(t *testing.T, linkWS, realWS string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	mkfifoPath, err := exec.LookPath("mkfifo")
	if err != nil {
		return
	}
	fifoPath := filepath.Join(realWS, "pipe.star")
	if out, err := exec.CommandContext(t.Context(), mkfifoPath, fifoPath).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo %s: %v (%s)", fifoPath, err, string(out))
	}
	if _, _, err := readConfinedRecipeFile(linkWS, "pipe.star"); err == nil {
		t.Fatal("readConfinedRecipeFile accepted FIFO target")
	}
}

func TestTopologyTrackerEvictsOldestInactiveOverCap(t *testing.T) {
	t.Parallel()
	tracker := newTopologyTracker()
	tracker.maxEntries = 3

	tracker.record("t1-active", agent.TopologySnapshot{Recipe: "boost", ActiveCount: 1})
	tracker.record("t2-idle", agent.TopologySnapshot{Recipe: "boost", DoneCount: 1})
	tracker.record("t3-idle", agent.TopologySnapshot{Recipe: "boost", DoneCount: 1})
	tracker.record("t4-idle", agent.TopologySnapshot{Recipe: "boost", DoneCount: 1})

	assertSnapshotPresent(t, tracker, "t1-active", true)
	assertSnapshotPresent(t, tracker, "t2-idle", false)
	assertSnapshotPresent(t, tracker, "t3-idle", true)
	assertSnapshotPresent(t, tracker, "t4-idle", true)

	unsub := tracker.Subscribe("t3-idle", func(rpc.TopologyUpdatedNotification) {})
	defer unsub()
	tracker.record("t5-active", agent.TopologySnapshot{Recipe: "swarm", ActiveCount: 2})
	assertSnapshotPresent(t, tracker, "t1-active", true)
	assertSnapshotPresent(t, tracker, "t3-idle", true)
	assertSnapshotPresent(t, tracker, "t4-idle", false)
	assertSnapshotPresent(t, tracker, "t5-active", true)

	tracker.record("t6-active", agent.TopologySnapshot{Recipe: "swarm", ActiveCount: 1})
	if got := len(tracker.snapshots); got != 3 {
		t.Fatalf("snapshot count = %d, want hard cap 3", got)
	}
	assertSnapshotPresent(t, tracker, "t1-active", false)
	assertSnapshotPresent(t, tracker, "t6-active", true)
}

func assertSnapshotPresent(t *testing.T, tracker *topologyTracker, threadID string, want bool) {
	t.Helper()
	_, ok := tracker.lookup(threadID)
	if ok != want {
		t.Fatalf("lookup(%q) = %v, want %v", threadID, ok, want)
	}
}

type gatedYieldProvider struct {
	yieldModelProvider
	gate    chan struct{}
	onStart func()
}

func (p gatedYieldProvider) Stream(ctx context.Context, req model.Request) (model.Stream, error) {
	if p.onStart != nil {
		p.onStart()
	}
	select {
	case <-p.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return p.yieldModelProvider.Stream(ctx, req)
}

func newGatedYieldHost(t *testing.T, provider model.Provider) *agent.Host {
	t.Helper()
	store, err := journal.Open(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatalf("journal.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	host, err := agent.NewHost(agent.HostConfig{
		Journal: store,
		Config: config.Config{
			Product:  config.ProductDalgona,
			Model:    "openai/gpt-test",
			Approval: config.ApprovalYolo,
			Sandbox:  config.SandboxConfig{Mode: config.SandboxOff},
		},
		Product: config.ProductDalgona,
		Logger:  slog.New(slog.DiscardHandler),
		Providers: func(agent.RetryFunc) (*model.Registry, error) {
			reg := model.NewRegistry()
			return reg, reg.Register("openai", provider)
		},
		Tools: func(context.Context, string, string) ([]tool.Tool, error) { return nil, nil },
		Runner: func(_ context.Context, _, _ string) (runner.Runner, error) {
			return runner.NewLocal(t.TempDir())
		},
	})
	if err != nil {
		t.Fatalf("agent.NewHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host
}

func TestRecipeChildrenRegisterInPostboxForSiblingMail(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	var startedCount atomic.Int32
	bothStarted := make(chan struct{})
	var once sync.Once
	host := newGatedYieldHost(t, gatedYieldProvider{
		gate: gate,
		onStart: func() {
			if startedCount.Add(1) == 2 {
				once.Do(func() { close(bothStarted) })
			}
		},
	})
	pb, err := orchestrate.NewPostbox(t.Context(), orchestrate.PostboxOptions{Host: host, Sessions: true, UserID: "test"})
	if err != nil {
		t.Fatalf("NewPostbox: %v", err)
	}
	t.Cleanup(func() { _ = pb.Close(context.Background()) })

	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "peer-mail",
		Graph: &scripthost.Graph{
			Nodes: []scripthost.Node{
				{ID: "worker-a", Prompt: "alpha"},
				{ID: "worker-b", Prompt: "beta"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	recipes := newRecipeRunner(newTopologyTracker(), func() *orchestrate.Postbox { return pb }, slog.New(slog.DiscardHandler))
	t.Cleanup(recipes.close)

	postErrCh := make(chan error, 1)
	go func() {
		defer close(gate)
		<-bothStarted
		postErrCh <- sendSiblingPeerMail(t.Context(), host, pb, parent.ID())
	}()

	repoDir := initTempGitRepo(t)

	err = parent.RunExternalTurn(t.Context(), "run peer-mail", func(turnCtx context.Context) error {
		fx := scripthost.NewEffects(parent, scripthost.Config{Logger: slog.New(slog.DiscardHandler)})
		if _, _, startErr := fx.Started(script.RunStart{ID: "run-peer-1", Entry: "peer-mail", Source: []byte("{}"), Args: jsontext.Value("null")}); startErr != nil {
			return startErr
		}
		_, runErr := orchestrate.Run(turnCtx, plan, orchestrate.RunSpec{
			RunID:   "run-peer-1",
			RepoDir: repoDir,
			Worker:  recipes.nodeWorker(parent, "run-peer-1"),
			Postbox: pb,
		})
		compErr := fx.Completed("run-peer-1", script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value("null")})
		if runErr != nil {
			return runErr
		}
		return compErr
	})
	if err != nil {
		t.Fatalf("RunExternalTurn: %v", err)
	}
	if postErr := <-postErrCh; postErr != nil {
		t.Fatalf("sibling peer mail failed: %v", postErr)
	}
}

func sendSiblingPeerMail(ctx context.Context, host *agent.Host, pb *orchestrate.Postbox, parentID string) error {
	for _, info := range host.AllThreads() {
		if info.Parent != parentID {
			continue
		}
		child, err := host.Resume(ctx, info.ID)
		if err != nil {
			return err
		}
		_, state, err := child.Records()
		if err != nil || state.TurnID == "" {
			continue
		}
		sender, err := pb.Bind(ctx, info.ID, state.TurnID)
		if err != nil {
			return err
		}
		target := "worker-b"
		if strings.Contains(info.Preview, "beta") {
			target = "worker-a"
		}
		_, err = sender.Post(ctx, orchestrate.PostboxRequest{OperationID: "op-peer-1", To: target, Text: "ping from sibling"})
		return err
	}
	return context.DeadlineExceeded
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("ok\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	return repoDir
}
