package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestWritableRootsResolveSymlinkAndSkipMissingOptional(t *testing.T) {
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
	missing := filepath.Join(base, "missing-optional")
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Sandbox = config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			WritableRoots: []string{link, missing},
		}
		h.cfg.SandboxCause = func() string { return "" }
	})
	thread := h.start()
	compiled, err := thread.CompiledSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compiled.WritableRoots, filepath.Clean(realResolved)) {
		t.Fatalf("writable roots %q do not contain %q", compiled.WritableRoots, realResolved)
	}
	if len(compiled.SkippedRoots) != 1 || compiled.SkippedRoots[0].Path != missing {
		t.Fatalf("skipped roots = %+v, want [%q]", compiled.SkippedRoots, missing)
	}
}
