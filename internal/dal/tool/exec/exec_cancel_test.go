package exec

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type midGraceCancelRunner struct {
	runner.Runner
	mu       sync.Mutex
	signals  []runner.Signal
	termSent chan struct{}
	termOnce sync.Once
	killed   bool
}

func newMidGraceCancelRunner() *midGraceCancelRunner {
	return &midGraceCancelRunner{termSent: make(chan struct{})}
}

func (r *midGraceCancelRunner) Start(context.Context, runner.ProcessSpec) error { return nil }

func (r *midGraceCancelRunner) Signal(_ context.Context, _ string, signal runner.Signal) error {
	r.mu.Lock()
	r.signals = append(r.signals, signal)
	if signal == runner.SignalTerm {
		r.termOnce.Do(func() { close(r.termSent) })
	}
	if signal == runner.SignalKill {
		r.killed = true
	}
	r.mu.Unlock()
	return nil
}

func (r *midGraceCancelRunner) Read(_ context.Context, _ string, _ int64) (runner.Output, error) {
	r.mu.Lock()
	killed := r.killed
	r.mu.Unlock()
	if killed {
		return runner.Output{Exit: &runner.Exit{Code: 137}, Path: "runs/mid-grace/out"}, nil
	}
	return runner.Output{Alive: true, Path: "runs/mid-grace/out"}, nil
}

func TestExecCancelMidGraceEscalatesImmediatelyToKill(t *testing.T) {
	fake := newMidGraceCancelRunner()
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	toolExec := New()
	toolExec.grace = 10 * time.Second
	toolExec.killWait = 10 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan execOutcome, 1)
	started := time.Now()
	go func() {
		result, err := toolExec.Run(ctx, tool.Call{ID: "mid-grace", Args: jsontext.Value(`{"command":"true","timeout_ms":50}`)}, env)
		done <- execOutcome{result: result, runErr: err}
	}()
	select {
	case <-fake.termSent:
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM was never sent")
	}
	cancel()
	outcome := awaitExecOutcome(t, done)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("cancel mid-grace took %s, want immediate escalation", elapsed)
	}
	if !errors.Is(outcome.runErr, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", outcome.runErr)
	}
	if outcome.result.ExitCode == nil || *outcome.result.ExitCode != 137 {
		t.Fatalf("exit code = %v, want 137", outcome.result.ExitCode)
	}
	fake.mu.Lock()
	signals := append([]runner.Signal(nil), fake.signals...)
	fake.mu.Unlock()
	requireTermThenKill(t, signals)
}

type hungReadRunner struct {
	runner.Runner
	mu      sync.Mutex
	signals []runner.Signal
}

func (r *hungReadRunner) Start(context.Context, runner.ProcessSpec) error { return nil }

func (r *hungReadRunner) Signal(_ context.Context, _ string, signal runner.Signal) error {
	r.mu.Lock()
	r.signals = append(r.signals, signal)
	r.mu.Unlock()
	return nil
}

func (r *hungReadRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	<-ctx.Done()
	return runner.Output{}, ctx.Err()
}

func TestExecCancelWithHungRunnerDoesNotHang(t *testing.T) {
	fake := &hungReadRunner{}
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	toolExec := New()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	started := time.Now()
	result, err := toolExec.Run(ctx, tool.Call{ID: "hung-cancel", Args: jsontext.Value(`{"command":"true","timeout_ms":10000}`)}, env)
	elapsed := time.Since(started)
	if elapsed > 4*time.Second {
		t.Fatalf("hung runner cancel took %s, want bounded escalation under 4s", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "timed out") {
		t.Fatalf("cancel error reported timeout: %v", err)
	}
	if result.OK {
		t.Fatal("canceled run reported OK")
	}
	fake.mu.Lock()
	signals := append([]runner.Signal(nil), fake.signals...)
	fake.mu.Unlock()
	requireTermThenKill(t, signals)
}

func requireTermThenKill(t *testing.T, signals []runner.Signal) {
	t.Helper()
	if len(signals) != 2 || signals[0] != runner.SignalTerm || signals[1] != runner.SignalKill {
		t.Fatalf("signals = %v, want [TERM KILL]", signals)
	}
}
