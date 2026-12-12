package search

import (
	"context"
	"encoding/json/jsontext"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type captureSpecRunner struct {
	runner.Runner
	spec runner.ProcessSpec
}

func (r *captureSpecRunner) Start(_ context.Context, spec runner.ProcessSpec) error {
	r.spec = spec
	return nil
}

func (r *captureSpecRunner) Read(_ context.Context, _ string, _ int64) (runner.Output, error) {
	raw := encodeOutcome(outcome{Text: "ok"})
	return runner.Output{Data: raw, Next: int64(len(raw)), Exit: &runner.Exit{Code: 0}}, nil
}

func (r *captureSpecRunner) Signal(context.Context, string, runner.Signal) error { return nil }

func TestSearchSubprocessUsesReadOnlySandbox(t *testing.T) {
	cwd := t.TempDir()
	capRunner := &captureSpecRunner{}
	denied := filepath.Join(t.TempDir(), "dalgona.sock")
	env := tool.Env{
		Runner:    capRunner,
		Cwd:       cwd,
		Snapshots: snapshot.New(),
		Sandbox: runner.Sandbox{
			Mode:          runner.SandboxWorkspaceWrite,
			Network:       runner.NetworkAllow,
			WritableRoots: []string{cwd},
			DeniedSockets: []string{denied},
		},
	}
	if _, err := New().Run(t.Context(), tool.Call{ID: "s-ro", Args: jsontext.Value(`{"mode":"find","pattern":"*.go"}`)}, env); err != nil {
		t.Fatalf("search Run: %v", err)
	}
	if capRunner.spec.Sandbox.Mode != runner.SandboxReadOnly {
		t.Fatalf("__search sandbox mode = %q, want %q", capRunner.spec.Sandbox.Mode, runner.SandboxReadOnly)
	}
	if len(capRunner.spec.Sandbox.WritableRoots) != 0 {
		t.Fatalf("__search writable roots = %q, want empty", capRunner.spec.Sandbox.WritableRoots)
	}
	if !slices.Equal(capRunner.spec.Sandbox.DeniedSockets, []string{denied}) {
		t.Fatalf("__search denied sockets = %q, want [%q]", capRunner.spec.Sandbox.DeniedSockets, denied)
	}
}

func TestSearchIndexSubprocessUsesStrictProfile(t *testing.T) {
	cwd := t.TempDir()
	genDir := t.TempDir()
	wantGenDir, err := filepath.EvalSymlinks(genDir)
	if err != nil {
		t.Fatal(err)
	}
	denied := filepath.Join(t.TempDir(), "dalgona.sock")
	capRunner := &captureSpecRunner{}
	prev := startBuildProcess
	var captured runner.ProcessSpec
	startBuildProcess = func(run runner.Runner, spec runner.ProcessSpec) error {
		captured = spec
		return run.Start(context.Background(), spec)
	}
	t.Cleanup(func() { startBuildProcess = prev })
	err = runBuilder(capRunner, buildJob{
		cwd:  cwd,
		root: filepath.Dir(genDir),
		gen:  filepath.Base(genDir),
		dir:  genDir,
		sandbox: runner.Sandbox{
			Mode:          runner.SandboxWorkspaceWrite,
			Network:       runner.NetworkAllow,
			DeniedSockets: []string{denied},
		},
	})
	if err != nil {
		t.Fatalf("runBuilder: %v", err)
	}
	if captured.Sandbox.Mode != runner.SandboxWorkspaceWrite {
		t.Fatalf("__search-index mode = %q, want %q", captured.Sandbox.Mode, runner.SandboxWorkspaceWrite)
	}
	if captured.Sandbox.Profile != runner.ProfileStrict {
		t.Fatalf("__search-index profile = %q, want %q", captured.Sandbox.Profile, runner.ProfileStrict)
	}
	if !slices.Equal(captured.Sandbox.WritableRoots, []string{filepath.Clean(wantGenDir)}) {
		t.Fatalf("__search-index writable roots = %q, want [%q]", captured.Sandbox.WritableRoots, filepath.Clean(wantGenDir))
	}
	if captured.Sandbox.CacheDir != "" {
		t.Fatalf("__search-index cache dir = %q, want empty under ProfileStrict", captured.Sandbox.CacheDir)
	}
}
