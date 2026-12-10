package patch

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type failStageRunner struct{ runner.Runner }

func (r failStageRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if strings.Contains(path, ".dalgona-tmp-") {
		return errors.New("injected staging failure")
	}
	return r.Runner.WriteFile(ctx, path, data, perm)
}

type failRestoreRunner struct {
	runner.Runner
	cwd    string
	aCalls int
	bCalls int
	silent bool
}

func (r *failRestoreRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	switch path {
	case filepath.Join(r.cwd, "a.txt"):
		r.aCalls++
		if r.aCalls == 2 && r.silent {
			return nil
		}
		if r.aCalls == 2 {
			return errors.New("injected restore failure")
		}
	case filepath.Join(r.cwd, "b.txt"):
		r.bCalls++
		if r.bCalls == 1 {
			return errors.New("injected second-file failure")
		}
	}
	return r.Runner.WriteFile(ctx, path, data, perm)
}

type cancelAfterFirstRunner struct {
	runner.Runner
	cwd    string
	calls  int
	cancel context.CancelFunc
}

func (r *cancelAfterFirstRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if path != filepath.Join(r.cwd, "a.txt") && path != filepath.Join(r.cwd, "b.txt") {
		return r.Runner.WriteFile(ctx, path, data, perm)
	}
	r.calls++
	if r.calls == 1 {
		r.cancel()
	}
	if r.calls == 2 {
		return errors.New("injected second-file failure")
	}
	return r.Runner.WriteFile(ctx, path, data, perm)
}

func TestCancellationAfterFirstMutationStillRestores(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "a.txt", "a-before\n")
	writeFixture(t, cwd, "b.txt", "b-before\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	env.Runner = &cancelAfterFirstRunner{Runner: env.Runner, cwd: cwd, cancel: cancel}
	input := `{"changes":[{"path":"a.txt","old":"a-before","new":"a-after"},{"path":"b.txt","old":"b-before","new":"b-after"}]}`
	plan, err := New("replace").Plan(t.Context(), tool.Call{ID: "call", Args: jsontext.Value(input)}, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, applyErr := plan.Apply(ctx); applyErr == nil {
		t.Fatal("canceled commit succeeded")
	}
	if actual := readFixture(t, cwd, "a.txt"); actual != "a-before\n" {
		t.Fatalf("canceled commit left %q", actual)
	}
	if actual := readFixture(t, cwd, "b.txt"); actual != "b-before\n" {
		t.Fatalf("second target changed to %q", actual)
	}
	matches, err := filepath.Glob(filepath.Join(cwd, "*.dalgona-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("patch residue remains: %v", matches)
	}
}
