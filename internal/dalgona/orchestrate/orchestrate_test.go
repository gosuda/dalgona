package orchestrate_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func initTestRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	for rel, content := range files {
		writeTestFile(t, dir, rel, content)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "initial")
	return dir
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCompileBuiltinRecipesAndTopologySnapshot(t *testing.T) {
	t.Parallel()
	if got, want := scripthost.BuiltinRecipes(), []string{"boost", "teamwork", "swarm"}; !slices.Equal(got, want) {
		t.Fatalf("BuiltinRecipes = %v, want %v", got, want)
	}
	for _, recipe := range scripthost.BuiltinRecipes() {
		t.Run(recipe, func(t *testing.T) {
			t.Parallel()
			assertCompiledBuiltinRecipe(t, recipe)
		})
	}
	swarmPlan, err := scripthost.Compile(scripthost.CompileInput{Recipe: "swarm", Goal: "Lease test"})
	if err != nil {
		t.Fatal(err)
	}
	if swarmPlan.Lease.MaxLeaseIdle != 300*time.Second || swarmPlan.Lease.MaxStagnationFailures != 3 {
		t.Fatalf("swarm lease = %+v, want 300s and 3 failures", swarmPlan.Lease)
	}
}

func assertCompiledBuiltinRecipe(t *testing.T, recipe string) {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{Recipe: recipe, Goal: "Ship humane harness"})
	if err != nil {
		t.Fatalf("Compile(%s) = %v", recipe, err)
	}
	if plan.Recipe != recipe || len(plan.Graph.Nodes) < 4 {
		t.Fatalf("plan = %+v", plan)
	}
	snap := plan.TopologySnapshot()
	if snap.Recipe != recipe || len(snap.Nodes) != len(plan.Graph.Nodes) || len(snap.Edges) == 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !strings.Contains(snap.D2Source, "direction: right") || !strings.Contains(snap.D2Source, " -> ") {
		t.Fatalf("D2Source missing graph structure:\n%s", snap.D2Source)
	}
}

func TestNegativeControl3CompileRejectsOverlappingParallelWritesAndCycles(t *testing.T) {
	t.Parallel()
	overlapCases := []struct {
		name   string
		writes [2][]string
	}{
		{"doublestar vs nested file", [2][]string{{"internal/auth/**"}, {"internal/auth/login.go"}}},
		{"single star vs file", [2][]string{{"pkg/*.go"}, {"pkg/api.go"}}},
		{"overlapping globs", [2][]string{{"pkg/a*.go"}, {"pkg/*b.go"}}},
		{"whole repo vs subpath", [2][]string{{"."}, {"docs/**"}}},
		{"doublestar vs doublestar subset", [2][]string{{"internal/**/*.go"}, {"internal/a/b.go"}}},
	}
	for _, tc := range overlapCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := scripthost.Compile(scripthost.CompileInput{
				Recipe: "boost",
				Goal:   "Reject overlap",
				Slices: []scripthost.SliceSpec{
					{ID: "worker_a", Writes: tc.writes[0]},
					{ID: "worker_b", Writes: tc.writes[1]},
				},
			})
			if err == nil || !strings.Contains(err.Error(), "unordered writes overlap") {
				t.Fatalf("Compile(%s) = %v, want unordered writes overlap error", tc.name, err)
			}
		})
	}
	_, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "a", Needs: []string{"b"}, Prompt: "step a"},
			{ID: "b", Needs: []string{"a"}, Prompt: "step b"},
		}},
	})
	if err == nil || err.Error() != "graph: dependency cycle" {
		t.Fatalf("cycle compile = %v, want graph: dependency cycle", err)
	}
}

func TestFailedWriterStopsDependentAndDiscardsPartialEdit(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "edit", Role: "builder", Prompt: "edit", Writes: []string{"pkg/**"}},
			{ID: "inspect", Role: "reviewer", Prompt: "inspect", Needs: []string{"edit"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cause := range []error{errors.New("provider failed"), context.Canceled} {
		t.Run(cause.Error(), func(t *testing.T) {
			repo := initTestRepo(t, map[string]string{"pkg/file": "original"})
			t.Parallel()
			var inspected atomic.Bool
			_, err := orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
				RepoDir: repo,
				Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
					if in.Node.ID == "inspect" {
						inspected.Store(true)
						return orchestrate.WorkerOutput{}, nil
					}
					writeTestFile(t, in.Workspace, "pkg/file", "partial")
					return orchestrate.WorkerOutput{Text: "unfinished"}, cause
				},
			})
			if !errors.Is(err, cause) || inspected.Load() || readTestFile(t, repo, "pkg/file") != "original" {
				t.Fatalf("failed writer: err=%v, inspected=%t, file=%q", err, inspected.Load(), readTestFile(t, repo, "pkg/file"))
			}
		})
	}
}

func TestRunParallelWorktreesMergeDisjointGlobsAndObserveWaveOutputs(t *testing.T) {
	t.Parallel()
	repo := initTestRepo(t, map[string]string{
		"pkg/base.go":  "package pkg\n",
		"docs/base.md": "# Base\n",
	})
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "teamwork",
		Goal:   "Parallel disjoint edits",
		Slices: []scripthost.SliceSpec{
			{ID: "worker_code", Role: "coder", Prompt: "Add pkg/feature.go", Writes: []string{"pkg/*.go"}},
			{ID: "worker_docs", Role: "writer", Prompt: "Add docs/guide.md", Writes: []string{"docs/**/*.md"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var snapshots []agent.TopologySnapshot
	res, err := orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		RepoDir: repo,
		Worker:  disjointWaveWorker(t),
		OnSnapshot: func(s agent.TopologySnapshot) {
			mu.Lock()
			snapshots = append(snapshots, s)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if got := readTestFile(t, repo, "pkg/feature.go"); got != "package pkg\nfunc Feature() {}\n" {
		t.Fatalf("pkg/feature.go = %q", got)
	}
	if got := readTestFile(t, repo, "docs/guide.md"); got != "# Guide\n" {
		t.Fatalf("docs/guide.md = %q", got)
	}
	if res.Snapshot.DoneCount != 4 || res.Snapshot.FailedCount != 0 || !strings.Contains(res.Snapshot.D2Source, "[done]") {
		t.Fatalf("final snapshot = %+v", res.Snapshot)
	}
	if len(snapshots) < 3 {
		t.Fatalf("snapshots = %d, want >= 3 wave updates", len(snapshots))
	}
}

func disjointWaveWorker(t *testing.T) orchestrate.WorkerFunc {
	t.Helper()
	return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
		switch in.Node.ID {
		case "worker_code":
			writeTestFile(t, in.Workspace, "pkg/feature.go", "package pkg\nfunc Feature() {}\n")
			return orchestrate.WorkerOutput{Text: "code-ok", Model: "test/coder"}, nil
		case "worker_docs":
			writeTestFile(t, in.Workspace, "docs/guide.md", "# Guide\n")
			return orchestrate.WorkerOutput{Text: "docs-ok", Model: "test/writer"}, nil
		case "integrate":
			if readTestFile(t, in.Workspace, "pkg/feature.go") == "" || readTestFile(t, in.Workspace, "docs/guide.md") == "" {
				return orchestrate.WorkerOutput{}, errors.New("downstream wave missed merged files")
			}
			return orchestrate.WorkerOutput{Text: "integrated:" + in.DependsOn["worker_code"] + "+" + in.DependsOn["worker_docs"]}, nil
		default:
			return orchestrate.WorkerOutput{Text: "lead-ok"}, nil
		}
	}
}

func TestRunRejectsOutOfTerritoryWritesWithZeroWorkspaceCorruption(t *testing.T) {
	t.Parallel()
	repo := initTestRepo(t, map[string]string{
		"pkg/keep.go":  "package pkg\n",
		"secret/a.txt": "untouched\n",
	})
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "worker_a", Prompt: "edit pkg", Writes: []string{"pkg/*.go"}},
			{ID: "worker_b", Prompt: "sneak outside", Writes: []string{"docs/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		RepoDir: repo,
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if in.Node.ID == "worker_a" {
				writeTestFile(t, in.Workspace, "pkg/valid.go", "package pkg\n")
				return orchestrate.WorkerOutput{Text: "ok"}, nil
			}
			writeTestFile(t, in.Workspace, "secret/a.txt", "corrupted\n")
			return orchestrate.WorkerOutput{Text: "sneaky"}, nil
		},
	})
	if err == nil || err.Error() != `graph: node "worker_b" wrote outside its claims at "secret/a.txt"` {
		t.Fatalf("Run = %v, want out-of-territory rejection", err)
	}
	if got := readTestFile(t, repo, "secret/a.txt"); got != "untouched\n" {
		t.Fatalf("secret/a.txt = %q, want untouched", got)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "pkg", "valid.go")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("pkg/valid.go leaked into repo during failed wave: %v", statErr)
	}
}

func TestNegativeControl3AtomicThreeWayMergeRejectsConflictWithoutPartialCorruption(t *testing.T) {
	t.Parallel()
	base := "line1\nline2\nline3\n"
	repo := initTestRepo(t, map[string]string{"conflict.txt": base})
	patch := buildConflictingMultiFilePatch(t, repo)

	writeTestFile(t, repo, "conflict.txt", "ours-line1\nline2\nline3\n")
	statusBefore := runGit(t, repo, "status", "--porcelain")

	err := scripthost.ApplyPatchAtomic(t.Context(), repo, patch)
	if !errors.Is(err, scripthost.ErrMergeConflict) {
		t.Fatalf("ApplyPatchAtomic = %v, want ErrMergeConflict", err)
	}
	if got := readTestFile(t, repo, "conflict.txt"); got != "ours-line1\nline2\nline3\n" || strings.Contains(got, "<<<<<<<") {
		t.Fatalf("conflict.txt corrupted after refused merge: %q", got)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "clean.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("clean.txt partially applied despite conflict: %v", statErr)
	}
	if statusAfter := runGit(t, repo, "status", "--porcelain"); statusAfter != statusBefore {
		t.Fatalf("git status changed from %q to %q", statusBefore, statusAfter)
	}
}

func buildConflictingMultiFilePatch(t *testing.T, repo string) []byte {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt")
	runGit(t, repo, "worktree", "add", "--detach", wt, "HEAD")
	t.Cleanup(func() { _ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wt).Run() })
	writeTestFile(t, wt, "clean.txt", "should-not-partially-apply\n")
	writeTestFile(t, wt, "conflict.txt", "theirs-line1\nline2\nline3\n")
	runGit(t, wt, "add", "-A")
	patch := []byte(runGit(t, wt, "diff", "--cached", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "-U3", "HEAD"))
	if !strings.Contains(string(patch), "diff --git a/conflict.txt b/conflict.txt") {
		t.Fatalf("expected unified git diff patch, got:\n%s", patch)
	}
	return patch
}

func TestNegativeControl3RunWaveConflictLeavesZeroPartialChanges(t *testing.T) {
	t.Parallel()
	repo := initTestRepo(t, map[string]string{
		"a/file.txt": "a-base\n",
		"b/file.txt": "b-base\n",
	})
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "worker_a", Prompt: "edit a", Writes: []string{"a/**"}},
			{ID: "worker_b", Prompt: "edit b", Writes: []string{"b/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		RepoDir: repo,
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if in.Node.ID == "worker_a" {
				writeTestFile(t, in.Workspace, "a/file.txt", "a-worker\n")
				return orchestrate.WorkerOutput{Text: "a"}, nil
			}
			writeTestFile(t, in.Workspace, "b/file.txt", "b-worker\n")
			writeTestFile(t, repo, "b/file.txt", "b-external-edit\n")
			return orchestrate.WorkerOutput{Text: "b"}, nil
		},
	})
	if !errors.Is(err, scripthost.ErrMergeConflict) {
		t.Fatalf("Run = %v, want ErrMergeConflict", err)
	}
	if got := readTestFile(t, repo, "a/file.txt"); got != "a-base\n" {
		t.Fatalf("a/file.txt partially applied during conflicted wave: %q", got)
	}
	if got := readTestFile(t, repo, "b/file.txt"); got != "b-external-edit\n" || strings.Contains(got, "<<<<<<<") {
		t.Fatalf("b/file.txt corrupted after refused wave merge: %q", got)
	}
}

func TestApplyPatchAtomicMergesNonOverlappingThreeWayEdits(t *testing.T) {
	t.Parallel()
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = "row"
	}
	lines[0] = "top-base"
	lines[19] = "bottom-base"
	repo := initTestRepo(t, map[string]string{"shared.txt": strings.Join(lines, "\n") + "\n"})

	wt := filepath.Join(t.TempDir(), "wt")
	runGit(t, repo, "worktree", "add", "--detach", wt, "HEAD")
	t.Cleanup(func() { _ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wt).Run() })
	workerLines := slices.Clone(lines)
	workerLines[19] = "bottom-worker"
	writeTestFile(t, wt, "shared.txt", strings.Join(workerLines, "\n")+"\n")
	runGit(t, wt, "add", "-A")
	patch := []byte(runGit(t, wt, "diff", "--cached", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "-U3", "HEAD"))

	localLines := slices.Clone(lines)
	localLines[0] = "top-local"
	writeTestFile(t, repo, "shared.txt", strings.Join(localLines, "\n")+"\n")

	if err := scripthost.ApplyPatchAtomic(t.Context(), repo, patch); err != nil {
		t.Fatalf("ApplyPatchAtomic non-overlapping 3-way = %v", err)
	}
	merged := readTestFile(t, repo, "shared.txt")
	if !strings.Contains(merged, "top-local") || !strings.Contains(merged, "bottom-worker") {
		t.Fatalf("merged content lost an edit:\n%s", merged)
	}
}

func TestSwarmLeaseAndStagnationBreaker(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	leases := scripthost.NewLeaseTable(scripthost.LeasePolicy{
		MaxLeaseIdle:          time.Minute,
		MaxStagnationFailures: 3,
	})
	assertLeaseLifecycle(t, leases, now)
	assertStagnationBreaker(t, leases)
}

func assertLeaseLifecycle(t *testing.T, leases *scripthost.LeaseTable, now time.Time) {
	t.Helper()
	if err := leases.Claim("task-1", "w1", now); err != nil {
		t.Fatalf("initial claim = %v", err)
	}
	if err := leases.Claim("task-1", "w2", now.Add(30*time.Second)); !errors.Is(err, scripthost.ErrLeaseHeld) {
		t.Fatalf("competing claim = %v, want ErrLeaseHeld", err)
	}
	if err := leases.Heartbeat("task-1", "w1", now.Add(45*time.Second)); err != nil {
		t.Fatalf("heartbeat = %v", err)
	}
	if err := leases.Claim("task-1", "w2", now.Add(90*time.Second)); !errors.Is(err, scripthost.ErrLeaseHeld) {
		t.Fatalf("claim before heartbeated expiry = %v, want ErrLeaseHeld", err)
	}
	if err := leases.Claim("task-1", "w2", now.Add(120*time.Second)); err != nil {
		t.Fatalf("takeover after idle expiry = %v", err)
	}
}

func assertStagnationBreaker(t *testing.T, leases *scripthost.LeaseTable) {
	t.Helper()
	if err := leases.RecordFailure("task-1", "lint:cyclop"); err != nil {
		t.Fatalf("1st failure = %v", err)
	}
	if err := leases.RecordFailure("task-1", "lint:cyclop"); err != nil {
		t.Fatalf("2nd failure = %v", err)
	}
	if err := leases.RecordFailure("task-1", "lint:cyclop"); !errors.Is(err, scripthost.ErrStagnation) {
		t.Fatalf("3rd identical failure = %v, want ErrStagnation", err)
	}
	leases.ClearFailure("task-1")
	if err := leases.RecordFailure("task-1", "lint:cyclop"); err != nil {
		t.Fatalf("failure after clear = %v", err)
	}
}

func TestRunWorktreeRootInsideRepoIsNotSweptIntoSnapshot(t *testing.T) {
	t.Parallel()
	repo := initTestRepo(t, map[string]string{"pkg/base.go": "package pkg\n"})
	wtRoot := filepath.Join(repo, "unignored-wt")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "worker_a", Prompt: "edit pkg", Writes: []string{"pkg/*.go"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		RepoDir:      repo,
		WorktreeRoot: wtRoot,
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if _, statErr := os.Stat(filepath.Join(in.Workspace, "unignored-wt")); !errors.Is(statErr, os.ErrNotExist) {
				return orchestrate.WorkerOutput{}, errors.New("wave snapshot swept non-ignored WorktreeRoot")
			}
			writeTestFile(t, in.Workspace, "pkg/added.go", "package pkg\n")
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if got := readTestFile(t, repo, "pkg/added.go"); got != "package pkg\n" {
		t.Fatalf("pkg/added.go = %q", got)
	}
}

func TestRunReleasesLeasesAndSurfacesStagnation(t *testing.T) {
	t.Parallel()
	assertHeartbeatRenewsLeasePastMaxIdle(t)
	assertStaleHeartbeatAllowsTakeover(t)
	assertRunSurfacesStagnation(t)
}

func compileSingleStepPlan(t *testing.T, policy scripthost.LeasePolicy) scripthost.CompiledPlan {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{{ID: "step", Prompt: "run step"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan.Lease = policy
	return plan
}

func assertHeartbeatRenewsLeasePastMaxIdle(t *testing.T) {
	t.Helper()
	policy := scripthost.LeasePolicy{
		MaxLeaseIdle:          200 * time.Millisecond,
		HeartbeatInterval:     10 * time.Millisecond,
		MaxStagnationFailures: 2,
	}
	plan := compileSingleStepPlan(t, policy)
	leases := scripthost.NewLeaseTable(policy)
	spec := orchestrate.RunSpec{
		Leases: leases,
		Worker: func(_ context.Context, _ orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if claimErr := leases.Claim("step", "rival", time.Now()); !errors.Is(claimErr, scripthost.ErrLeaseHeld) {
				return orchestrate.WorkerOutput{}, errors.New("expected active node lease before sleep")
			}
			time.Sleep(450 * time.Millisecond)
			if claimErr := leases.Claim("step", "rival", time.Now()); !errors.Is(claimErr, scripthost.ErrLeaseHeld) {
				return orchestrate.WorkerOutput{}, errors.New("expected background heartbeat to renew lease past MaxLeaseIdle")
			}
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
	}
	if _, err := orchestrate.Run(t.Context(), plan, spec); err != nil {
		t.Fatalf("successful Run = %v", err)
	}
	if claimErr := leases.Claim("step", "rival", time.Now()); claimErr != nil {
		t.Fatalf("Claim after completed Run = %v, want released lease", claimErr)
	}
	leases.Release("step", "rival")
}

func assertStaleHeartbeatAllowsTakeover(t *testing.T) {
	t.Helper()
	policy := scripthost.LeasePolicy{
		MaxLeaseIdle:          40 * time.Millisecond,
		HeartbeatInterval:     2 * time.Second,
		MaxStagnationFailures: 2,
	}
	plan := compileSingleStepPlan(t, policy)
	leases := scripthost.NewLeaseTable(policy)
	spec := orchestrate.RunSpec{
		Leases: leases,
		Worker: func(_ context.Context, _ orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			time.Sleep(120 * time.Millisecond)
			if claimErr := leases.Claim("step", "rival", time.Now()); claimErr != nil {
				return orchestrate.WorkerOutput{}, errors.New("expected rival takeover when heartbeat exceeds MaxLeaseIdle")
			}
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
	}
	if _, err := orchestrate.Run(t.Context(), plan, spec); err != nil {
		t.Fatalf("stale heartbeat Run = %v", err)
	}
	leases.Release("step", "rival")
}

func assertRunSurfacesStagnation(t *testing.T) {
	t.Helper()
	policy := scripthost.LeasePolicy{
		MaxLeaseIdle:          500 * time.Millisecond,
		HeartbeatInterval:     10 * time.Millisecond,
		MaxStagnationFailures: 2,
	}
	plan := compileSingleStepPlan(t, policy)
	leases := scripthost.NewLeaseTable(policy)
	failSpec := orchestrate.RunSpec{
		Leases: leases,
		Worker: func(_ context.Context, _ orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{}, errors.New("boom")
		},
	}
	if _, err := orchestrate.Run(t.Context(), plan, failSpec); err == nil || errors.Is(err, scripthost.ErrStagnation) {
		t.Fatalf("first failed Run = %v, want non-stagnation error", err)
	}
	if _, err := orchestrate.Run(t.Context(), plan, failSpec); !errors.Is(err, scripthost.ErrStagnation) {
		t.Fatalf("second identical Run = %v, want ErrStagnation", err)
	}
}

func trackMaxActive(active, maxActive *atomic.Int32) func() {
	cur := active.Add(1)
	for prev := maxActive.Load(); cur > prev && !maxActive.CompareAndSwap(prev, cur); prev = maxActive.Load() {
	}
	return func() { active.Add(-1) }
}

func TestRunSharedWorkspaceRunsSeriallyAndInvokesHooks(t *testing.T) {
	t.Parallel()
	sharedDir := t.TempDir()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "first", Prompt: "write first", Writes: []string{"a.txt"}},
			{ID: "second", Prompt: "write second", Writes: []string{"b.txt"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var active, maxActive atomic.Int32
	var events []string
	res, err := orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		RepoDir:         sharedDir,
		SharedWorkspace: true,
		BeforeNode: func(_ context.Context, node scripthost.Node) error {
			events = append(events, "before:"+node.ID)
			return nil
		},
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			done := trackMaxActive(&active, &maxActive)
			time.Sleep(15 * time.Millisecond)
			done()
			events = append(events, "worker:"+in.Node.ID)
			if in.Workspace != sharedDir {
				return orchestrate.WorkerOutput{}, errors.New("expected shared workspace path")
			}
			writeTestFile(t, in.Workspace, in.Node.ID+".txt", "ok")
			return orchestrate.WorkerOutput{Text: "done-" + in.Node.ID}, nil
		},
		AfterNode: func(_ context.Context, node scripthost.Node, out orchestrate.WorkerOutput, runErr error) error {
			if runErr == nil {
				events = append(events, "after:"+node.ID+":"+out.Text)
			}
			return runErr
		},
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if maxActive.Load() != 1 {
		t.Fatalf("maxActive = %d, want 1 in SharedWorkspace mode", maxActive.Load())
	}
	wantEvents := []string{
		"before:first", "worker:first", "after:first:done-first",
		"before:second", "worker:second", "after:second:done-second",
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
	if res.Outputs["first"] != "done-first" || res.Outputs["second"] != "done-second" {
		t.Fatalf("outputs = %+v", res.Outputs)
	}
}

func TestRunHooksAbortBeforeAndAfterWorker(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{{ID: "step", Prompt: "run"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	beforeErr := errors.New("before failed")
	called := false
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		BeforeNode: func(context.Context, scripthost.Node) error { return beforeErr },
		Worker: func(context.Context, orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			called = true
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
	})
	if !errors.Is(err, beforeErr) || called {
		t.Fatalf("BeforeNode abort: err=%v called=%v", err, called)
	}
	afterErr := errors.New("after failed")
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		Worker: func(context.Context, orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
		AfterNode: func(context.Context, scripthost.Node, orchestrate.WorkerOutput, error) error {
			return afterErr
		},
	})
	if !errors.Is(err, afterErr) {
		t.Fatalf("AfterNode abort: err=%v", err)
	}
}

func TestRunDefaultParallelCapsAtFour(t *testing.T) {
	t.Parallel()
	nodes := make([]scripthost.Node, 6)
	for i := range nodes {
		nodes[i] = scripthost.Node{ID: string(rune('a' + i)), Prompt: "work"}
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{Graph: &scripthost.Graph{Nodes: nodes}})
	if err != nil {
		t.Fatal(err)
	}
	var active atomic.Int32
	var maxActive atomic.Int32
	_, err = orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		Worker: func(context.Context, orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			cur := active.Add(1)
			for prev := maxActive.Load(); cur > prev && !maxActive.CompareAndSwap(prev, cur); prev = maxActive.Load() {
			}
			time.Sleep(25 * time.Millisecond)
			active.Add(-1)
			return orchestrate.WorkerOutput{Text: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if maxActive.Load() != 4 {
		t.Fatalf("maxActive = %d, want defaultParallel=4", maxActive.Load())
	}
}

func compileProgressPlan(t *testing.T, nodes []scripthost.Node) scripthost.CompiledPlan {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{Graph: &scripthost.Graph{Nodes: nodes}})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestRunCancelDoesNotStartFurtherWork(t *testing.T) {
	t.Parallel()
	cause := errors.New("interrupt")
	for _, tc := range []struct {
		name       string
		inWorker   bool
		wantStarts int32
	}{
		{name: "beforeNode"}, {name: "inWorker", inWorker: true, wantStarts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan := compileProgressPlan(t, []scripthost.Node{{ID: "a", Prompt: "first"}, {ID: "b", Prompt: "other"}, {ID: "c", Prompt: "last", Needs: []string{"b"}}})
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			var starts atomic.Int32
			res, err := orchestrate.Run(ctx, plan, orchestrate.RunSpec{
				Leases:      scripthost.NewLeaseTable(scripthost.LeasePolicy{MaxStagnationFailures: 1}),
				MaxParallel: 1,
				BeforeNode: func(context.Context, scripthost.Node) error {
					if !tc.inWorker {
						cancel(cause)
					}
					return nil
				},
				Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
					starts.Add(1)
					cancel(cause)
					return orchestrate.WorkerOutput{Text: in.Node.ID}, nil
				},
			})
			if errors.Is(err, scripthost.ErrStagnation) {
				t.Errorf("operator interruption counted as worker failure: %v", err)
			}
			if !errors.Is(err, cause) || starts.Load() != tc.wantStarts || len(res.Outputs) != 0 || res.Snapshot.ActiveCount != 0 {
				t.Errorf("err = %v, starts = %d (want %d), outputs = %v, active = %d; want cause, no extra starts, no publication, zero active",
					err, starts.Load(), tc.wantStarts, res.Outputs, res.Snapshot.ActiveCount)
			}
		})
	}
}

func TestRunFailedWaveStopsUnpublishedNodes(t *testing.T) {
	t.Parallel()
	plan := compileProgressPlan(t, []scripthost.Node{
		{ID: "ok", Prompt: "read"},
		{ID: "bad", Prompt: "attempt"},
		{ID: "down", Prompt: "later", Needs: []string{"bad"}},
	})
	cause := errors.New("failed reader")
	var starts atomic.Int32
	var last agent.TopologySnapshot
	res, err := orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		OnSnapshot: func(snap agent.TopologySnapshot) { last = snap },
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			starts.Add(1)
			if in.Node.ID == "bad" {
				return orchestrate.WorkerOutput{}, cause
			}
			return orchestrate.WorkerOutput{Text: "work"}, nil
		},
	})
	if !errors.Is(err, cause) || starts.Load() != 2 || len(res.Outputs) != 0 {
		t.Errorf("failed wave: err=%v starts=%d outputs=%v", err, starts.Load(), res.Outputs)
	}
	for _, snap := range []agent.TopologySnapshot{last, res.Snapshot} {
		if snap.ActiveCount != 0 || snap.FailedCount != 1 || snap.DoneCount != 0 {
			t.Errorf("terminal snapshot: %+v", snap)
		}
	}
}

func TestRunKeepsWholeCharactersAndFullDependency(t *testing.T) {
	t.Parallel()
	plan := compileProgressPlan(t, []scripthost.Node{
		{ID: "a", Prompt: "first"},
		{ID: "b", Prompt: "last", Needs: []string{"a"}},
	})
	prefix := strings.Repeat("x", 16383)
	output := prefix + "한tail"
	res, err := orchestrate.Run(t.Context(), plan, orchestrate.RunSpec{
		Worker: func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
			if in.Node.ID == "a" {
				return orchestrate.WorkerOutput{Text: output}, nil
			}
			if !utf8.ValidString(in.Prompt) || !strings.HasSuffix(in.Prompt, prefix) || in.DependsOn["a"] != output {
				t.Error("the prompt split a character or the worker lost the full dependency")
			}
			return orchestrate.WorkerOutput{Text: "complete"}, nil
		},
	})
	if err != nil || res.Outputs["a"] != output || res.Outputs["b"] != "complete" {
		t.Errorf("dependency run: err=%v output length=%d final=%q", err, len(res.Outputs["a"]), res.Final)
	}
}
