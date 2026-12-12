package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func withDalRunWorker(t *testing.T, fn scripthost.WorkerFunc) {
	t.Helper()
	prev := dalRunWorker
	dalRunWorker = fn
	t.Cleanup(func() { dalRunWorker = prev })
}

func initDalTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestDalRunBuiltinAndStarlarkRecipes(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	recipeSrc := `
def build(spec):
    return {
        "recipe": "solo",
        "nodes": [
            {"id": "step1", "role": "explorer", "prompt": "goal=" + spec.get("goal", "") + " n=" + str(spec.get("n", 0))},
            {"id": "step2", "role": "reviewer", "prompt": "tag=" + spec.get("tag", ""), "needs": ["step1"]},
        ],
    }
`
	if err := os.WriteFile(filepath.Join(work, "solo.star"), []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{Text: in.Node.ID + ":" + in.Prompt}, nil
	})

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"run", "solo.star", "ship", "it", "--arg", "n=3", "--arg", "tag=alpha"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("solo.star exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "step2:") || !strings.Contains(out.String(), "tag=alpha") || !strings.Contains(out.String(), "goal=ship it n=3") {
		t.Fatalf("solo.star stdout = %q", out.String())
	}

	initDalTestGitRepo(t, work)
	out.Reset()
	errOut.Reset()
	code = run(t.Context(), []string{"run", "boost", "audit", "cache"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("boost exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "audit cache") {
		t.Fatalf("boost stdout = %q", out.String())
	}
}

func TestDalRunRejectsMalformedArgsAndFailures(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	for _, args := range [][]string{{}, {"--arg", "a=1"}, {"boost", "--arg"}, {"boost", "--arg", "bad"}, {"boost", "--unknown"}} {
		var out, errOut bytes.Buffer
		if code := runRecipe(t.Context(), home, args, &out, &errOut); code != 2 {
			t.Fatalf("args %q: exit = %d, want 2 (stderr=%q)", args, code, errOut.String())
		}
	}

	for _, args := range [][]string{{"nonexistent"}, {"missing.star"}} {
		var out, errOut bytes.Buffer
		if code := runRecipe(t.Context(), home, args, &out, &errOut); code != 1 {
			t.Fatalf("args %q: exit = %d, want 1 (stderr=%q)", args, code, errOut.String())
		}
	}

	initDalTestGitRepo(t, work)
	withDalRunWorker(t, func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{}, errors.New("worker boom")
	})
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"run", "boost", "fail"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "worker boom") {
		t.Fatalf("worker failure exit = %d, stderr = %q", code, errOut.String())
	}
}

func TestDalRunEnforcesWriteClaimsAndGitRequirement(t *testing.T) {
	work := setupScopedDalRunWorkspace(t)
	assertScopedDalRunRejectsNonGit(t)

	initDalTestGitRepo(t, work)
	assertScopedDalRunRejectsOutsideWrite(t, work)
	assertScopedDalRunAppliesClaimedWrite(t, work)
}

func setupScopedDalRunWorkspace(t *testing.T) string {
	t.Helper()
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	recipeSrc := `
def build(spec):
    return {
        "recipe": "scoped",
        "nodes": [
            {"id": "edit", "role": "builder", "prompt": "edit allowed", "writes": ["allowed/**"]},
        ],
    }
`
	if err := os.WriteFile(filepath.Join(work, "scoped.star"), []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	return work
}

func assertScopedDalRunRejectsNonGit(t *testing.T) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{Text: "ok"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "not a git repository") {
		t.Fatalf("non-git writing recipe exit = %d, stderr = %q", code, errOut.String())
	}
}

func assertScopedDalRunRejectsOutsideWrite(t *testing.T, work string) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		if in.Workspace == "" || in.Workspace == work {
			t.Errorf("writing node workspace = %q, want isolated worktree", in.Workspace)
		}
		if err := os.WriteFile(filepath.Join(in.Workspace, "escape.txt"), []byte("bad\n"), 0o600); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		return scripthost.WorkerOutput{Text: "escaped"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "wrote outside its claims") {
		t.Fatalf("out-of-claim write exit = %d, stderr = %q", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(work, "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("out-of-claim file leaked to live checkout: %v", err)
	}
}

func assertScopedDalRunAppliesClaimedWrite(t *testing.T, work string) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		target := filepath.Join(in.Workspace, "allowed", "ok.txt")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		if err := os.WriteFile(target, []byte("good\n"), 0o600); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		return scripthost.WorkerOutput{Text: "applied"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("in-claim write exit = %d, stderr = %q", code, errOut.String())
	}
	data, err := os.ReadFile(filepath.Join(work, "allowed", "ok.txt"))
	if err != nil || string(data) != "good\n" {
		t.Fatalf("allowed/ok.txt = %q, %v; want good", string(data), err)
	}
}
