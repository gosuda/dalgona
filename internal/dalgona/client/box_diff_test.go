package client

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
)

func runGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func gitWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "core.autocrlf", "false")
	runGit(t, dir, "config", "core.eol", "lf")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func writeHello(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApplyDiffReportsConflicts(t *testing.T) {
	cwd := gitWorkspace(t)
	writeHello(t, cwd, "two from box\n")
	diff := runGit(t, cwd, "diff", "--no-ext-diff", "--no-color", "--binary")
	writeHello(t, cwd, "three from local\n")
	runGit(t, cwd, "commit", "-qam", "local")

	err := ApplyDiff(t.Context(), cwd, diff)
	conflict, ok := errors.AsType[*ConflictError](err)
	if !ok || !slices.Equal(conflict.Files, []string{"hello.txt"}) {
		t.Fatalf("ApplyDiff error = %v, want conflict in hello.txt", err)
	}
	if want := "remote: pull left conflict markers in:\n  hello.txt\n"; conflict.Report() != want {
		t.Fatalf("report %q, want %q", conflict.Report(), want)
	}
}

func TestConflictReportListsEachFileOnItsOwnLine(t *testing.T) {
	conflict := &ConflictError{Files: []string{"a.txt", "dir/b.txt"}}
	if want := "remote: pull left conflict markers in:\n  a.txt\n  dir/b.txt\n"; conflict.Report() != want {
		t.Fatalf("report %q, want %q", conflict.Report(), want)
	}
}

func TestApplyDiffInRepoSubdirectory(t *testing.T) {
	box := gitWorkspace(t)
	writeHello(t, box, "two from box\n")
	diff := runGit(t, box, "diff", "--no-ext-diff", "--no-color", "--binary")
	repo := gitWorkspace(t)
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo, "hello.txt"), filepath.Join(sub, "hello.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qam", "move")

	if err := ApplyDiff(t.Context(), sub, diff); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(sub, "hello.txt")); err != nil || string(got) != "two from box\n" {
		t.Fatalf("sub/hello.txt = %q, %v", got, err)
	}
}

type clampedBoxRunner struct {
	runner.Runner
	workspace string
}

func (c clampedBoxRunner) Start(ctx context.Context, spec runner.ProcessSpec) error {
	spec.Dir = c.workspace
	if len(spec.Argv) >= 3 && spec.Argv[0] == "sh" && spec.Argv[1] == "-c" {
		spec.Argv = slices.Clone(spec.Argv)
		spec.Argv[2] = strings.ReplaceAll(spec.Argv[2], boxWorkspace, filepath.ToSlash(c.workspace))
	}
	return c.Runner.Start(ctx, spec)
}

func (c clampedBoxRunner) ReadFile(ctx context.Context, path string) ([]byte, error) {
	rel, err := filepath.Rel(c.workspace, filepath.Clean(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return nil, errors.New("runner: path escapes exec-server root")
	}
	return c.Runner.ReadFile(ctx, path)
}

func TestBoxDiffStaysInsideExecServerRoot(t *testing.T) {
	workspace := gitWorkspace(t)
	baseline := strings.TrimSpace(string(runGit(t, workspace, "rev-parse", "HEAD")))
	writeHello(t, workspace, "updated in box\n")

	local, err := runner.NewLocal(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	diff, err := BoxDiff(ctx, clampedBoxRunner{Runner: local, workspace: workspace}, baseline)
	if err != nil {
		t.Fatalf("BoxDiff failed under exec-server root clamp: %v", err)
	}
	if !strings.Contains(string(diff), "+updated in box") {
		t.Fatalf("BoxDiff = %q, want updated hello.txt hunk", string(diff))
	}
}
