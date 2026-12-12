package exec_test

import (
	"context"
	"encoding/json/jsontext"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	exectool "github.com/gosuda/dalgona/internal/dal/tool/exec"
)

type scriptedExecRunner struct {
	runner.Runner
	spec   runner.ProcessSpec
	output string
	code   int
}

func (r *scriptedExecRunner) Start(_ context.Context, spec runner.ProcessSpec) error {
	r.spec = spec
	return nil
}

func (r *scriptedExecRunner) Read(_ context.Context, _ string, offset int64) (runner.Output, error) {
	if offset > 0 {
		return runner.Output{Next: offset, Exit: &runner.Exit{Code: r.code}}, nil
	}
	data := []byte(r.output)
	return runner.Output{Data: data, Next: int64(len(data)), Exit: &runner.Exit{Code: r.code}}, nil
}

func (r *scriptedExecRunner) Signal(context.Context, string, runner.Signal) error { return nil }

func TestExecAttachesSandboxDenialHintAndMeta(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	outside := t.TempDir()
	blockedFile := filepath.Join(outside, "secret.txt")
	fake := &scriptedExecRunner{
		output: "touch: cannot touch '" + blockedFile + "': Permission denied\n",
		code:   1,
	}
	env := tool.Env{
		Runner: fake,
		Cwd:    cwd,
		Sandbox: runner.Sandbox{
			Mode:          runner.SandboxWorkspaceWrite,
			Network:       runner.NetworkDeny,
			Profile:       runner.ProfileWorkspace,
			WritableRoots: []string{cwd},
			CacheDir:      filepath.Join(cwd, ".cache"),
		},
	}
	res, err := exectool.New().Run(t.Context(), tool.Call{ID: "c-deny", Args: jsontext.Value(`{"command":"touch x"}`)}, env)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.OK {
		t.Fatal("OK = true on exit 1, want false")
	}
	requirePreservedSandbox(t, fake.spec.Sandbox, env.Sandbox)
	if !strings.Contains(string(res.Output), "[sandbox]") || !strings.Contains(string(res.Output), outside) {
		t.Fatalf("output = %q, want [sandbox] hint naming %q", res.Output, outside)
	}
	requireDenialMeta(t, res.Meta, outside)
}

func requirePreservedSandbox(t *testing.T, got, want runner.Sandbox) {
	t.Helper()
	if got.Network != want.Network || got.Profile != want.Profile || got.CacheDir != want.CacheDir {
		t.Fatalf("spec.Sandbox dropped fields: got=%+v want=%+v", got, want)
	}
}

func requireDenialMeta(t *testing.T, raw jsontext.Value, wantDir string) {
	t.Helper()
	meta, err := runner.DecodeDenialMeta(raw)
	if err != nil || meta == nil {
		t.Fatalf("decode denial metadata %q: %v", raw, err)
	}
	diag := meta.Diagnosis
	if diag.BlockedDir != wantDir || diag.RawPath != filepath.Join(wantDir, "secret.txt") {
		t.Fatalf("denial paths = %+v, want secret.txt inside %q", diag, wantDir)
	}
	if diag.Kind != "filesystem-or-sandbox-denied" || !strings.Contains(diag.Hint, wantDir) {
		t.Fatalf("missing filesystem denial diagnosis for %q: %+v", wantDir, diag)
	}
}

func TestExecOmitsSandboxDenialHintWhenSandboxOff(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	outside := t.TempDir()
	fake := &scriptedExecRunner{
		output: "touch: cannot touch '" + filepath.Join(outside, "secret.txt") + "': Permission denied\n",
		code:   1,
	}
	env := tool.Env{
		Runner:  fake,
		Cwd:     cwd,
		Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
	}
	res, err := exectool.New().Run(t.Context(), tool.Call{ID: "c-off", Args: jsontext.Value(`{"command":"touch x"}`)}, env)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(string(res.Output), "[sandbox]") || len(res.Meta) != 0 {
		t.Fatalf("sandbox off attached denial hint/meta: output=%q meta=%q", res.Output, res.Meta)
	}
}

func TestExecReadOnlyDenialHint(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	fake := &scriptedExecRunner{
		output: "sh: cannot create " + filepath.Join(cwd, "out.txt") + ": Permission denied\n",
		code:   1,
	}
	env := tool.Env{
		Runner:  fake,
		Cwd:     cwd,
		Sandbox: runner.Sandbox{Mode: runner.SandboxReadOnly},
	}
	res, err := exectool.New().Run(t.Context(), tool.Call{ID: "c-ro", Args: jsontext.Value(`{"command":"echo hi > out.txt"}`)}, env)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(string(res.Output), "[sandbox]") || !strings.Contains(string(res.Output), "read-only mode") {
		t.Fatalf("output = %q, want [sandbox] read-only mode hint", res.Output)
	}
}
