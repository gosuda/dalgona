package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestReopenedUndoRefusesForbiddenTargetBeforeCheckingDrift(t *testing.T) {
	outside := outsideUndoRoot(t)
	h := newHarness(t)
	path := filepath.Join(outside, "outside.txt")
	thread := journalApprovedUndoEdit(t, h, path, config.SandboxWorkspaceWrite)
	thread = reopenThread(t, h, thread.ID())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h.write("local.txt", "drift")
	requireUnsafeUndo(t, thread, path)
	if data, err := os.ReadFile(filepath.Join(h.cwd, "local.txt")); err != nil || string(data) != "drift" {
		t.Fatalf("refused undo changed local target: %q, %v", data, err)
	}
}
