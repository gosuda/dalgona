package main

import (
	"bytes"
	"context"
	"errors"
	"os"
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

	withDalRunWorker(t, func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{}, errors.New("worker boom")
	})
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"run", "boost", "fail"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "worker boom") {
		t.Fatalf("worker failure exit = %d, stderr = %q", code, errOut.String())
	}
}
