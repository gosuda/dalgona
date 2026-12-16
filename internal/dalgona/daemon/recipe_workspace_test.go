package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type nestedWorkspaceCase struct {
	name, claim, target string
	wantFailure         bool
}

func TestRecipeRunnerIsolatesNestedWorkspace(t *testing.T) {
	t.Parallel()
	for _, tc := range []nestedWorkspaceCase{
		{"relative glob", "*.txt", "result.txt", false},
		{"outside claim", "*.go", "result.txt", true},
		{"above dot", ".", "../result.txt", true},
	} {
		t.Run(tc.name, tc.run)
	}
}

func (tc nestedWorkspaceCase) run(t *testing.T) {
	t.Parallel()
	cwd, snap := runNestedWorkspaceRecipe(t, tc.claim, tc.target)
	settled := snap.DoneCount
	if tc.wantFailure {
		settled = snap.FailedCount
	}
	if settled != 1 {
		t.Fatalf("unexpected recipe result: %+v", snap)
	}
	data, err := os.ReadFile(filepath.Join(cwd, tc.target))
	if tc.wantFailure && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unclaimed change reached live workspace: %q, %v", data, err)
	}
	if !tc.wantFailure && (err != nil || string(data) != "isolated\n") {
		t.Fatalf("nested result = %q, %v", data, err)
	}
}

func runNestedWorkspaceRecipe(t *testing.T, claim, target string) (string, agent.TopologySnapshot) {
	t.Helper()
	cwd := filepath.Join(initTempGitRepo(t), "app[1]")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	host := newYieldTestHost(t)
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	r := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(r.close)
	r.worker = func(*agent.Thread, string) orchestrate.WorkerFunc {
		return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if in.Workspace == cwd || filepath.Base(in.Workspace) != filepath.Base(cwd) {
				t.Errorf("worker cwd = %q, want isolated copy of %q", in.Workspace, cwd)
				return orchestrate.WorkerOutput{}, errors.New("wrong workspace")
			}
			return orchestrate.WorkerOutput{Text: "ok"}, os.WriteFile(filepath.Join(in.Workspace, target), []byte("isolated\n"), 0o600)
		}
	}
	node := scripthost.Node{ID: "edit", Prompt: "edit", Writes: []string{claim}}
	plan := scripthost.CompiledPlan{Recipe: "nested", Graph: scripthost.Graph{Nodes: []scripthost.Node{node}}}
	r.execute(recipeLaunch{thread: parent, cwd: cwd, runID: "nested", plan: plan})
	snap, ok := r.topology.lookup(parent.ID())
	if !ok {
		t.Fatalf("unexpected recipe result: %+v", snap)
	}
	return cwd, snap
}

func TestRecipeRunHookRejectsWritingPlanOutsideGit(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	const readOnly = `plan = {"recipe": "look", "nodes": [{"id": "inspect", "prompt": "check"}]}`
	if err := os.WriteFile(filepath.Join(workspace, "look.star"), []byte(readOnly), 0o600); err != nil {
		t.Fatal(err)
	}
	host := newYieldTestHost(t)
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: workspace})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Close() })
	r := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(r.close)
	r.worker = stubRecipeWorker()
	hook := r.hook(host)

	_, err = hook(t.Context(), rpc.RecipeRunParams{ThreadID: parent.ID(), Target: "boost", Prompt: "fix cache"})
	var rpcErr *rpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeInvalidParams {
		t.Fatalf("boost outside git = %v, want invalid params rejection before launch", err)
	}
	if snap, ok := r.topology.lookup(parent.ID()); ok {
		t.Fatalf("rejected launch published topology %+v", snap)
	}

	if _, err := hook(t.Context(), rpc.RecipeRunParams{ThreadID: parent.ID(), Target: "look.star"}); err != nil {
		t.Fatalf("read-only recipe outside git: %v", err)
	}
	assertReadOnlyRecipeDone(t, r, parent.ID())
}

func assertReadOnlyRecipeDone(t *testing.T, r *recipeRunner, threadID string) {
	t.Helper()
	r.wg.Wait()
	if snap, ok := r.topology.lookup(threadID); !ok || snap.DoneCount != 1 || snap.ActiveCount != 0 {
		t.Fatalf("read-only topology = %+v, %v; want one done node", snap, ok)
	}
}

func TestRecipeRunnerFailsTopologyWhenWorkspaceResolutionFails(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	host := newYieldTestHost(t)
	parent, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Close() })
	r := newRecipeRunner(newTopologyTracker(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(r.close)
	r.worker = func(*agent.Thread, string) orchestrate.WorkerFunc {
		return func(context.Context, orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			t.Error("worker ran without a resolved workspace")
			return orchestrate.WorkerOutput{}, errors.New("unexpected worker")
		}
	}
	plan := scripthost.CompiledPlan{Recipe: "edit", Graph: scripthost.Graph{Nodes: []scripthost.Node{
		{ID: "plan", Prompt: "plan"},
		{ID: "edit", Prompt: "edit", Needs: []string{"plan"}, Writes: []string{"*.txt"}},
	}}}
	if err := r.launch(resolvedRecipeThread{thread: parent, cwd: cwd}, plan, "vanished-repo", nil); err != nil {
		t.Fatal(err)
	}
	r.wg.Wait()
	snap, ok := r.topology.lookup(parent.ID())
	if !ok || snap.ActiveCount != 0 || snap.FailedCount != len(plan.Graph.Nodes) {
		t.Fatalf("topology after workspace failure = %+v, %v; want every node failed", snap, ok)
	}
}
