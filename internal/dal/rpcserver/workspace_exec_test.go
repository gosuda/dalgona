package rpcserver

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type execFaultRunner struct {
	*runner.Local
	startErr  error
	failRead  func(string) error
	started   chan struct{}
	phantom   bool
	signalled atomic.Bool
}

func (f *execFaultRunner) Start(ctx context.Context, spec runner.ProcessSpec) error {
	if f.startErr != nil {
		return f.startErr
	}
	if f.phantom {
		return nil
	}
	err := f.Local.Start(ctx, spec)
	if err == nil && f.started != nil {
		f.started <- struct{}{}
	}
	return err
}

func (f *execFaultRunner) Read(ctx context.Context, id string, offset int64) (runner.Output, error) {
	if f.failRead != nil {
		return runner.Output{}, f.failRead(id)
	}
	if f.phantom {
		if f.signalled.Load() {
			return runner.Output{Next: offset, Exit: &runner.Exit{Code: 143, Signal: "TERM"}}, nil
		}
		return runner.Output{Next: offset, Alive: true}, nil
	}
	return f.Local.Read(ctx, id, offset)
}

func (f *execFaultRunner) Signal(ctx context.Context, id string, s runner.Signal) error {
	if f.phantom {
		f.signalled.Store(true)
		return nil
	}
	return f.Local.Signal(ctx, id, s)
}

func execFaultRig(t *testing.T) (*rig, *execFaultRunner) {
	t.Helper()
	r := newRig(t, "")
	fault := &execFaultRunner{}
	r.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
		local, err := runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		fault.Local = local
		return fault, err
	}
	r.openHost()
	return r, fault
}

func execText(w *workspaceWindow, workspaceID, text string) error {
	return w.call("dalgona/workspace/exec", map[string]any{"workspaceId": workspaceID, "text": text, "operationId": rpc.NewOperationID()}, nil)
}

func awaitRunnerEntries(t *testing.T, gate *gatedRunner, count int) {
	t.Helper()
	timeout := time.NewTimer(waitLimit)
	defer timeout.Stop()
	for range count {
		select {
		case <-gate.entered:
			timeout.Reset(waitLimit)
		case <-timeout.C:
			t.Fatalf("%d commands did not all reach the runner", count)
		}
	}
}

func requireCommandRefusedAtLimit(t *testing.T, w *workspaceWindow, gate *gatedRunner, workspaceID string) {
	t.Helper()
	extra := make(chan error, 1)
	go func() { extra <- execText(w, workspaceID, "printf fifth") }()
	select {
	case err := <-extra:
		close(gate.holdStart)
		refusedWith(t, err, rpc.ErrorLimitExceeded)
	case <-gate.entered:
		close(gate.holdStart)
		t.Fatal("a fifth concurrent command reached the runner")
	}
}

func TestWorkspaceExecLimitsConcurrentCommandsToFour(t *testing.T) {
	r, gate := gatedRig(t)
	w := openWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "terminal")
	gate.holdStart = make(chan struct{})
	ran := make(chan error, 4)
	for range 4 {
		go func() { ran <- execText(w, opened.WorkspaceID, "printf done") }()
	}
	awaitRunnerEntries(t, gate, 4)
	requireCommandRefusedAtLimit(t, w, gate, opened.WorkspaceID)
	for range 4 {
		if err := <-ran; err != nil {
			t.Fatalf("an admitted command failed: %v", err)
		}
	}
	gate.holdStart = nil
	if err := execText(w, opened.WorkspaceID, "printf sixth"); err != nil {
		t.Fatalf("a command after the four ended: %v", err)
	}
}

func TestWorkspaceExecMapsRunnerFailures(t *testing.T) {
	r, fault := execFaultRig(t)
	w := openWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "terminal")
	fault.startErr = errors.New("runner refused to start")
	refusedWith(t, execText(w, opened.WorkspaceID, "printf never"), rpc.ErrorUnavailable)
	fault.startErr = nil
	fault.failRead = func(id string) error {
		local := fault.Local
		t.Cleanup(func() {
			if err := runner.AwaitExit(context.Background(), local, id, waitLimit); err != nil {
				t.Errorf("waiting for lost command %s to exit: %v", id, err)
			}
		})
		return errors.New("runner lost the process")
	}
	refusedWith(t, execText(w, opened.WorkspaceID, "printf lost"), rpc.ErrorUnknownOutcome)
	fault.failRead = nil
	if err := execText(w, opened.WorkspaceID, "printf back"); err != nil {
		t.Fatalf("a command after the runner recovered: %v", err)
	}
}

type execOutcome struct {
	result workspaceExecResult
	err    error
}

func startExecHandler(ctx context.Context, s *server, params map[string]any) (<-chan execOutcome, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	done := make(chan execOutcome, 1)
	go func() {
		var out execOutcome
		raw, callErr := s.workspaceExec(ctx, encoded)
		if out.err = callErr; callErr == nil {
			out.err = json.Unmarshal(raw, &out.result)
		}
		done <- out
	}()
	return done, nil
}

func awaitExecOutcome(t *testing.T, done <-chan execOutcome) execOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(waitLimit):
		t.Fatal("the cancelled command did not return")
	}
	return execOutcome{}
}

func TestWorkspaceExecReportsCancelledTermination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probe command needs a POSIX sleep")
	}
	r, fault := execFaultRig(t)
	s, w := inspectedWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "terminal")
	fault.started = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	began := time.Now()
	done, err := startExecHandler(ctx, s, map[string]any{"workspaceId": opened.WorkspaceID, "text": "sleep 60", "operationId": rpc.NewOperationID()})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-fault.started:
	case <-time.After(waitLimit):
		t.Fatal("the command did not start")
	}
	cancel()
	out := awaitExecOutcome(t, done)
	if out.err != nil || out.result.Termination != "cancelled" {
		t.Fatalf("cancelled command returned %+v (%v), want termination cancelled", out.result, out.err)
	}
	if elapsed := time.Since(began); elapsed > 30*time.Second {
		t.Fatalf("cancelled command returned after %s, want the 60 s sleep stopped", elapsed)
	}
}

func TestWorkspaceExecReportsTimedOutAtTheDeadline(t *testing.T) {
	r := newRig(t, "")
	fault := &execFaultRunner{phantom: true}
	r.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
		local, err := runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		fault.Local = local
		return fault, err
	}
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		s, w := inspectedWorkspaceWindow(t, r)
		opened := w.open(startWorkspaceThread(t, r, r.cwd), "terminal")
		params, err := json.Marshal(map[string]any{"workspaceId": opened.WorkspaceID, "text": "sleep 600", "operationId": rpc.NewOperationID()})
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		raw, err := s.workspaceExec(t.Context(), params)
		elapsed := time.Since(began)
		if err != nil {
			t.Fatalf("a command past its deadline failed: %v", err)
		}
		requireTimedOut(t, raw)
		if elapsed < 120*time.Second || elapsed >= 125*time.Second {
			t.Fatalf("the command was stopped after %s, want the 120 s execution deadline", elapsed)
		}
		if !fault.signalled.Load() {
			t.Fatal("the command was not signalled at its deadline")
		}
	})
}

func requireTimedOut(t *testing.T, raw []byte) {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	exitCode, present := result["exitCode"]
	if result["termination"] != "timedOut" || !present || exitCode != nil {
		t.Fatalf("a command past its deadline returned %s, want termination timedOut and exitCode null", raw)
	}
}
