package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestWritableRootsResolveLongestExistingPrefix(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	realResolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(realResolved, "new")
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxWorkspaceWrite
		h.cfg.Config.SandboxWritableRoots = []string{filepath.Join(link, "new")}
		h.cfg.SandboxCause = func() string { return "" }
	})
	thread := h.start()
	sandbox, err := thread.ExecSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sandbox.WritableRoots, want) {
		t.Fatalf("writable roots %q do not contain %q", sandbox.WritableRoots, want)
	}
}
