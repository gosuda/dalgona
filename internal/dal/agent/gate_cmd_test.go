package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func TestGateCommandBoundsUnacknowledgedStop(t *testing.T) {
	for _, test := range []struct {
		name       string
		stallReads bool
		cause      error
	}{
		{name: "interrupt between reads", cause: errInterrupted},
		{name: "timeout during read", cause: errGateTimeout, stallReads: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop, release := context.WithTimeout(t.Context(), 20*time.Second)
				defer release()
				run := &stalledExecRunner{stop: stop, stallReads: test.stallReads}
				w := worker{t: &Thread{runner: run}}
				ctx, cancel := context.WithTimeoutCause(t.Context(), time.Millisecond, test.cause)
				defer cancel()
				started := time.Now()
				_, _, err := w.collectGateOutput(ctx, "gate-1")
				requireUnconfirmedGateStop(t, err, test.cause, run.signals)
				if elapsed := time.Since(started); elapsed > 9*time.Second || elapsed <= time.Millisecond {
					t.Fatalf("gate cleanup took %v, want a fresh bounded stop window", elapsed)
				}
			})
		})
	}
}

func TestGateCommandPreservesReadFailureWhileStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		readErr := errors.New("gate output unavailable")
		run := &readFailingRunner{readErr: readErr}
		w := worker{t: &Thread{runner: run}}
		_, _, err := w.collectGateOutput(t.Context(), "gate-2")
		requireUnconfirmedGateStop(t, err, readErr, run.signals)
	})
}

func requireUnconfirmedGateStop(t *testing.T, err, cause error, signals []runner.Signal) {
	t.Helper()
	if !errors.Is(err, cause) || !errors.Is(err, runner.ErrExitTimeout) {
		t.Fatalf("gate error = %v, want %v and an unconfirmed exit", err, cause)
	}
	if !slices.Equal(signals, []runner.Signal{runner.SignalTerm, runner.SignalKill}) {
		t.Fatalf("gate signals = %v, want TERM then KILL", signals)
	}
}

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
