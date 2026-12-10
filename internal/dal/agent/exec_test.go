package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type readFailingRunner struct {
	runner.Runner
	mu      sync.Mutex
	signals []runner.Signal
	readErr error
}

func (f *readFailingRunner) Read(context.Context, string, int64) (runner.Output, error) {
	return runner.Output{Alive: true}, f.readErr
}

func (f *readFailingRunner) Signal(_ context.Context, _ string, s runner.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, s)
	return nil
}

func TestCollectExecKillsWhenReadFailsWhileAlive(t *testing.T) {
	readErr := errors.New("read failed")
	run := &readFailingRunner{readErr: readErr}
	_, err := collectExec(t.Context(), run, "exec-1", ExecSpec{})
	if !errors.Is(err, readErr) {
		t.Fatalf("collectExec error = %v, want wrapped read error %v", err, readErr)
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if !slices.Contains(run.signals, runner.SignalKill) {
		t.Fatalf("signals %v after a failed read of a live process, want a KILL", run.signals)
	}
}

type stalledExecRunner struct {
	runner.Runner
	stop       context.Context
	signals    []runner.Signal
	stallReads bool
}

func (r *stalledExecRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	if !r.stallReads {
		return runner.Output{Alive: true}, nil
	}
	return runner.Output{}, r.await(ctx)
}

func (r *stalledExecRunner) Signal(ctx context.Context, _ string, signal runner.Signal) error {
	r.signals = append(r.signals, signal)
	return r.await(ctx)
}

func (r *stalledExecRunner) await(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stop.Done():
		return errors.New("the runner never replied")
	}
}

func TestCollectExecBoundsUnresponsiveRunner(t *testing.T) {
	for _, test := range []struct {
		name       string
		stallReads bool
	}{
		{name: "read and signal", stallReads: true},
		{name: "signal only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop, release := context.WithTimeout(t.Context(), 20*time.Second)
				defer release()
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				run := &stalledExecRunner{stop: stop, stallReads: test.stallReads}
				started := time.Now()
				result, err := collectExec(ctx, run, "exec-1", ExecSpec{Timeout: time.Second})
				if elapsed := time.Since(started); err == nil || elapsed > 6*time.Second {
					t.Fatalf("no confirmed exit: result = %+v, err = %v, elapsed %v; want error by the request deadline", result, err, elapsed)
				}
				synctest.Wait()
				if !slices.Equal(run.signals, []runner.Signal{runner.SignalTerm, runner.SignalKill}) {
					t.Fatalf("signals = %v; want TERM then KILL", run.signals)
				}
			})
		})
	}
}

type hostExecCmds struct {
	env, cap, fail, slow []string
}

func platformHostExecCmds() hostExecCmds {
	if runtime.GOOS == "windows" {
		return hostExecCmds{
			env:  []string{"cmd", "/C", `echo %DAL_SET%|%DAL_DROP%|%CD%`},
			cap:  []string{"cmd", "/C", "echo 0123456789abcdef"},
			fail: []string{"cmd", "/C", "exit /B 7"},
			slow: []string{"cmd", "/C", "ping -n 6 127.0.0.1 > NUL"},
		}
	}
	return hostExecCmds{
		env:  []string{"sh", "-c", `printf "%s|%s|%s\n" "$DAL_SET" "${DAL_DROP:-unset}" "$(pwd)"`},
		cap:  []string{"sh", "-c", "printf '0123456789abcdef'"},
		fail: []string{"sh", "-c", "exit 7"},
		slow: []string{"sh", "-c", "sleep 5"},
	}
}

func requireHostExecEnv(t *testing.T, h *harness, argv []string) {
	t.Helper()
	setVal := "present-val"
	t.Setenv("DAL_DROP", "should-be-unset")
	got, err := h.host.Exec(t.Context(), "env-check", ExecSpec{
		Argv:    argv,
		Dir:     h.cwd,
		Env:     map[string]*string{"DAL_SET": &setVal, "DAL_DROP": nil},
		Sandbox: config.SandboxOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode != 0 || !strings.Contains(string(got.Output), "present-val|unset|") {
		t.Fatalf("env result = %+v (%q)", got, got.Output)
	}
	if _, statErr := os.Stat(filepath.Join(h.home, "exec")); statErr != nil {
		t.Fatalf("exec runner dir missing under configured home: %v", statErr)
	}
}

func requireHostExecCap(t *testing.T, h *harness, argv []string) {
	t.Helper()
	var streamed bytes.Buffer
	got, err := h.host.Exec(t.Context(), "cap-check", ExecSpec{
		Argv:      argv,
		Dir:       h.cwd,
		Sandbox:   config.SandboxOff,
		OutputCap: 6,
		OnOutput:  func(chunk []byte) { streamed.Write(chunk) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.CapReached || len(got.Output) != 6 || streamed.Len() == 0 {
		t.Fatalf("cap result = %+v (%q), streamed=%q", got, got.Output, streamed.String())
	}
}

func TestHostExecEnvCapAndTimeout(t *testing.T) {
	h := newHarness(t)
	cmds := platformHostExecCmds()
	requireHostExecEnv(t, h, cmds.env)
	requireHostExecCap(t, h, cmds.cap)

	gotFail, err := h.host.Exec(t.Context(), "exit-check", ExecSpec{
		Argv:    cmds.fail,
		Dir:     h.cwd,
		Sandbox: config.SandboxOff,
	})
	if err != nil || gotFail.ExitCode != 7 {
		t.Fatalf("exit result = %+v, err = %v, want code 7", gotFail, err)
	}

	gotSlow, err := h.host.Exec(t.Context(), "timeout-check", ExecSpec{
		Argv:    cmds.slow,
		Dir:     h.cwd,
		Sandbox: config.SandboxOff,
		Timeout: 100 * time.Millisecond,
	})
	if err != nil || !gotSlow.TimedOut || gotSlow.ExitCode != execExitTimeout {
		t.Fatalf("timeout result = %+v, err = %v, want TimedOut with code %d", gotSlow, err, execExitTimeout)
	}
}
