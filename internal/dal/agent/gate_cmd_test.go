package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestReadOnlyThreadRefusesAndSkipsGateCommand(t *testing.T) {
	t.Parallel()
	t.Run("read-only thread refuses and skips gate", testReadOnlyGateSkipped)
	t.Run("writable top-level thread runs gate", testWritableGateRuns)
}

func testReadOnlyGateSkipped(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.GateCommand = "touch host-gate.ran; exit 2"
	})
	h.model.push(text("read-only answer"), text("resumed read-only answer"))
	thread := startSpecThread(t, h, ThreadSpec{ReadOnly: true, GateCommand: "touch spec-gate.ran; exit 2"})
	if got := thread.GateCommand(); got != "" {
		t.Fatalf("read-only GateCommand = %q, want empty", got)
	}
	thread.SetGateCommand("touch set-gate.ran; exit 2")
	if got := thread.GateCommand(); got != "" {
		t.Fatalf("read-only GateCommand after SetGateCommand = %q, want empty", got)
	}
	h.submit(thread, "inspect")
	h.waitIdle(thread)
	if turn := lastTurn(h.events(thread.ID())); turn.Status != statusCompleted {
		t.Fatalf("turn = %+v, want completed", turn)
	}
	if h.model.count() != 1 {
		t.Fatalf("model calls = %d, want 1", h.model.count())
	}
	assertNoGateArtifacts(t, h.cwd, "host-gate.ran", "spec-gate.ran", "set-gate.ran")
	id := thread.ID()
	if err := thread.Close(); err != nil {
		t.Fatal(err)
	}
	verifyResumedReadOnlyGate(t, h, id)
}

func testWritableGateRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.GateCommand = "touch writable-gate.ran"
	})
	h.model.push(text("writable answer"))
	thread := h.start()
	if got := thread.GateCommand(); got != "touch writable-gate.ran" {
		t.Fatalf("writable GateCommand = %q, want configured command", got)
	}
	h.submit(thread, "work")
	h.waitIdle(thread)
	if turn := lastTurn(h.events(thread.ID())); turn.Status != statusCompleted {
		t.Fatalf("turn = %+v, want completed", turn)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, "writable-gate.ran")); err != nil {
		t.Fatalf("expected writable-gate.ran to exist: %v", err)
	}
}

func verifyResumedReadOnlyGate(t *testing.T, h *harness, id string) {
	t.Helper()
	resumed, err := h.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := resumed.GateCommand(); got != "" {
		t.Fatalf("resumed read-only GateCommand = %q, want empty", got)
	}
	h.submit(resumed, "inspect again")
	h.waitIdle(resumed)
	if turn := lastTurn(h.events(id)); turn.Status != statusCompleted {
		t.Fatalf("resumed turn = %+v, want completed", turn)
	}
	if h.model.count() != 2 {
		t.Fatalf("model calls after resume = %d, want 2", h.model.count())
	}
	assertNoGateArtifacts(t, h.cwd, "host-gate.ran", "spec-gate.ran", "set-gate.ran")
}

func assertNoGateArtifacts(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("read-only thread executed gate artifact %s (err=%v)", name, err)
		}
	}
}
