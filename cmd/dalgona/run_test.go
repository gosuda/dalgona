package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
	model "github.com/gosuda/dalgona/llm"
)

func TestMain(m *testing.M) {
	if os.Getenv(boxFixtureEnvironment) != "" {
		main()
	}
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "daemon" && os.Getenv("DALGONA_TEST_BACKEND") != "" {
		os.Exit(serveTestBackend(os.Getenv("DALGONA_HOME")))
	}
	os.Exit(m.Run())
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startDaemon(t *testing.T, home string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	logs := &lockedBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"daemon"}, stdio{in: strings.NewReader(""), out: logs, errOut: logs})
	}()
	t.Cleanup(func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("daemon exit = %d, logs:\n%s", code, logs.String())
		}
	})
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(client.SocketPath(home)); err == nil {
			return
		}
	}
	t.Fatalf("daemon did not listen; logs:\n%s", logs.String())
}

func shortDaemonHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dalgona-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func withTestRecipeWorker(t *testing.T, fn func(*agent.Thread) orchestrate.WorkerFunc) {
	t.Helper()
	prev := recipeNodeWorker
	recipeNodeWorker = fn
	t.Cleanup(func() { recipeNodeWorker = prev })
}

func initRecipeRepository(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.invalid"}, {"commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestRunRecipeCompilesAndRunsThroughDaemon(t *testing.T) {
	home, work := shortDaemonHome(t), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("DALGONA_HOME", home)
	cfg := "model = \"openai/gpt-test\"\napproval = \"yolo\"\n\n[sandbox]\nmode = \"off\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	recipe := `
def build(spec):
    return {
        "recipe": "custom",
        "nodes": [
            {"id": "gather", "role": "explorer", "prompt": "goal=" + spec.get("goal", "") + " n=" + str(spec.get("n", 0))},
            {"id": "synth", "role": "reviewer", "prompt": "label=" + spec.get("label", ""), "needs": ["gather"]},
        ],
    }
`
	if err := os.WriteFile(filepath.Join(work, "flow.star"), []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	withTestRecipeWorker(t, func(_ *agent.Thread) orchestrate.WorkerFunc {
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{Text: in.Node.ID + ":" + in.Prompt}, nil
		}
	})
	t.Chdir(work)
	startDaemon(t, home)

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"run", "flow.star", "ship", "feature", "--arg", "n=2", "--arg", "label=plain text"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut})
	if code != 0 {
		t.Fatalf("star exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "synth:") || !strings.Contains(out.String(), "label=plain text") || !strings.Contains(out.String(), "goal=ship feature n=2") {
		t.Fatalf("star stdout = %q", out.String())
	}

	initRecipeRepository(t, work)

	out.Reset()
	errOut.Reset()
	code = run(t.Context(), []string{"run", "boost", "audit", "cache"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut})
	if code != 0 {
		t.Fatalf("boost exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "audit cache") {
		t.Fatalf("boost stdout = %q", out.String())
	}
}

func TestRunRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"--arg", "a=1"}, {"flow.star", "--arg"}, {"flow.star", "--arg", "novalue"}, {"boost", "--unknown"}} {
		var out, errOut bytes.Buffer
		if code := runWorkflow(t.Context(), args, stdio{out: &out, errOut: &errOut}); code != 2 {
			t.Fatalf("args %q: exit = %d, stderr = %q", args, code, errOut.String())
		}
	}
}

func TestWorkflowTopologyRecordedAndClearedThroughDaemon(t *testing.T) {
	work, peer := setupWorkflowTopologyDaemon(t)
	seen := map[string]bool{}
	verifyDaemonWorkflowTopology(t, daemonWorkflowCase{
		peer: peer, work: work, entry: "flow.star",
		recipe:   "two-step",
		wantCode: 0,
	}, seen)
	verifyDaemonWorkflowTopology(t, daemonWorkflowCase{
		peer: peer, work: work, entry: "fail.star",
		recipe:   "fail-step",
		failNode: "synth",
		wantCode: 1,
	}, seen)
}

type daemonWorkflowCase struct {
	peer     *rpc.Conn
	work     string
	entry    string
	recipe   string
	failNode string
	wantCode int
}

type workflowRunResult struct {
	code   int
	out    string
	errOut string
}

func setupWorkflowTopologyDaemon(t *testing.T) (string, *rpc.Conn) {
	t.Helper()
	home, work := shortDaemonHome(t), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("DALGONA_HOME", home)
	cfg := "model = \"openai/gpt-test\"\napproval = \"yolo\"\n\n[sandbox]\nmode = \"off\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	startDaemon(t, home)
	conn, err := net.DialTimeout("unix", client.SocketPath(home), 5*time.Second)
	if err != nil {
		t.Fatalf("dial daemon: %v", err)
	}
	peer := rpc.Dial(t.Context(), conn, quietClient{})
	t.Cleanup(func() { _ = peer.Close() })
	var initialized rpc.InitializeResult
	initParams := rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: "test", Version: config.Version()}}
	if err := peer.Initialize(t.Context(), initParams, &initialized); err != nil {
		t.Fatalf("initialize daemon peer: %v", err)
	}
	return work, peer
}

func verifyDaemonWorkflowTopology(t *testing.T, tc daemonWorkflowCase, seen map[string]bool) {
	t.Helper()
	writeTwoStepRecipe(t, filepath.Join(tc.work, tc.entry), tc.recipe)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	withTestRecipeWorker(t, gatedRecipeWorker(started, release, tc.failNode))
	done := launchDaemonRun(t, tc.entry)
	defer closeOnce(release)

	waitForGatherStart(t, started, done)
	threadID := nextDaemonThreadID(t, tc.peer, seen)
	active := readDaemonTopology(t, tc.peer, threadID)
	assertActiveRecipeTopology(t, active, tc.recipe)

	close(release)
	res := <-done
	if res.code != tc.wantCode {
		t.Fatalf("%s exit = %d, want %d (stdout=%q stderr=%q)", tc.entry, res.code, tc.wantCode, res.out, res.errOut)
	}
	cleared := readDaemonTopology(t, tc.peer, threadID)
	assertClearedWorkflowTopology(t, cleared, threadID, tc.recipe)
}

func writeTwoStepRecipe(t *testing.T, path, recipe string) {
	t.Helper()
	recipeSrc := `
plan = {
    "recipe": "` + recipe + `",
    "nodes": [
        {"id": "gather", "role": "explorer", "prompt": "step 1"},
        {"id": "synth", "role": "reviewer", "prompt": "step 2", "needs": ["gather"]},
    ],
}
`
	if err := os.WriteFile(path, []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gatedRecipeWorker(started chan<- struct{}, release <-chan struct{}, failNode string) func(*agent.Thread) orchestrate.WorkerFunc {
	return func(_ *agent.Thread) orchestrate.WorkerFunc {
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if in.Node.ID == "gather" {
				select {
				case started <- struct{}{}:
				default:
				}
				<-release
			}
			if failNode != "" && in.Node.ID == failNode {
				return orchestrate.WorkerOutput{}, errors.New("boom")
			}
			return orchestrate.WorkerOutput{Text: "done:" + in.Node.ID}, nil
		}
	}
}

func launchDaemonRun(t *testing.T, entry string) <-chan workflowRunResult {
	t.Helper()
	done := make(chan workflowRunResult, 1)
	go func() {
		var out, errOut bytes.Buffer
		code := run(t.Context(), []string{"run", entry}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut})
		done <- workflowRunResult{code: code, out: out.String(), errOut: errOut.String()}
	}()
	return done
}

func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func waitForGatherStart(t *testing.T, started <-chan struct{}, done <-chan workflowRunResult) {
	t.Helper()
	select {
	case <-started:
	case res := <-done:
		t.Fatalf("recipe exited early: exit=%d stdout=%q stderr=%q", res.code, res.out, res.errOut)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for gather node to start")
	}
}

func nextDaemonThreadID(t *testing.T, peer *rpc.Conn, seen map[string]bool) string {
	t.Helper()
	var list rpc.ThreadListResponse
	if err := peer.Call(t.Context(), "thread/list", rpc.ThreadListParams{}, &list); err != nil {
		t.Fatalf("thread/list: %v", err)
	}
	for _, th := range list.Data {
		if !seen[th.ID] {
			seen[th.ID] = true
			return th.ID
		}
	}
	t.Fatalf("no new workflow thread in thread/list: %+v", list.Data)
	return ""
}

func readDaemonTopology(t *testing.T, peer *rpc.Conn, threadID string) rpc.TopologyReadResult {
	t.Helper()
	var topo rpc.TopologyReadResult
	if err := peer.Call(t.Context(), rpc.MethodTopologyRead, rpc.TopologyReadParams{ThreadID: threadID}, &topo); err != nil {
		t.Fatalf("dalgona/topology/read(%s): %v", threadID, err)
	}
	return topo
}

func assertActiveRecipeTopology(t *testing.T, topo rpc.TopologyReadResult, recipe string) {
	t.Helper()
	if topo.Recipe != recipe || topo.ActiveCount != 2 {
		t.Fatalf("active topology header = %+v, want recipe=%q activeCount=2", topo, recipe)
	}
	assertTopologyNode(t, topo.Nodes, "gather", "explorer", "running")
	assertTopologyNode(t, topo.Nodes, "synth", "reviewer", "pending")
	wantEdge := rpc.TopologyEdge{From: "gather", To: "synth", Kind: "needs"}
	if !slices.Contains(topo.Edges, wantEdge) {
		t.Fatalf("active topology missing edge %+v: %+v", wantEdge, topo.Edges)
	}
	if !strings.Contains(topo.D2Source, "gather") || !strings.Contains(topo.D2Source, "synth") {
		t.Fatalf("active topology d2Source = %q, want gather and synth", topo.D2Source)
	}
}

func assertTopologyNode(t *testing.T, nodes []rpc.TopologyNode, id, role, state string) {
	t.Helper()
	found := slices.ContainsFunc(nodes, func(n rpc.TopologyNode) bool {
		return n.ID == id && n.Role == role && n.State == state
	})
	if !found {
		t.Fatalf("active topology missing node %s(%s/%s): %+v", id, role, state, nodes)
	}
}

func assertClearedWorkflowTopology(t *testing.T, topo rpc.TopologyReadResult, threadID, recipe string) {
	t.Helper()
	if topo.Recipe != "" || topo.ActiveCount != 0 {
		t.Fatalf("cleared topology header = %+v, want empty recipe and activeCount=0 (was %q)", topo, recipe)
	}
	if slices.ContainsFunc(topo.Nodes, func(n rpc.TopologyNode) bool { return n.ID == "gather" || n.ID == "synth" }) {
		t.Fatalf("cleared topology still contains recipe nodes: %+v", topo.Nodes)
	}
	if len(topo.Nodes) != 1 || topo.Nodes[0].ID != threadID || len(topo.Edges) != 0 {
		t.Fatalf("cleared topology = %+v, want root node %q only", topo, threadID)
	}
}

type runYieldProvider struct{}

func (runYieldProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test"}}, nil
}

func (runYieldProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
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

func newRunYieldHost(t *testing.T) *agent.Host {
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
			return reg, reg.Register("openai", runYieldProvider{})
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

func TestDefaultRecipeNodeWorkerPropagatesWorkspaceToChildCwd(t *testing.T) {
	t.Parallel()
	host := newRunYieldHost(t)
	repoDir, wtDir := t.TempDir(), t.TempDir()
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: repoDir})
	if err != nil {
		t.Fatalf("host.Start: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	var out orchestrate.WorkerOutput
	err = parent.RunExternalTurn(t.Context(), "run custom", func(turnCtx context.Context) error {
		fx := scripthost.NewEffects(parent, scripthost.Config{Logger: slog.New(slog.DiscardHandler)})
		if _, _, startErr := fx.Started(script.RunStart{ID: parent.ID(), Entry: "custom", Source: []byte("{}"), Args: jsontext.Value("null")}); startErr != nil {
			return startErr
		}
		var workErr error
		out, workErr = defaultRecipeNodeWorker(parent)(turnCtx, orchestrate.WorkerInput{
			Node:      scripthost.Node{ID: "worker-1", Prompt: "build in wt", Schema: jsontext.Value(`{"type":"string"}`)},
			Prompt:    "build in wt",
			Workspace: wtDir,
		})
		compErr := fx.Completed(parent.ID(), script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value("null")})
		if workErr != nil {
			return workErr
		}
		return compErr
	})
	if err != nil || out.Text != "\"done\"" {
		t.Fatalf("defaultRecipeNodeWorker = (%+v, %v), want text=\"done\"", out, err)
	}
	assertChildThreadCwd(t, host, parent.ID(), wtDir, repoDir)
}

func assertChildThreadCwd(t *testing.T, host *agent.Host, parentID, wantCwd, parentCwd string) {
	t.Helper()
	for _, info := range host.AllThreads() {
		if info.Parent == parentID {
			if info.Cwd != wantCwd || info.Cwd == parentCwd {
				t.Fatalf("child Cwd = %q, want worktree %q (parent %q)", info.Cwd, wantCwd, parentCwd)
			}
			return
		}
	}
	t.Fatalf("no child thread spawned for parent %s", parentID)
}
