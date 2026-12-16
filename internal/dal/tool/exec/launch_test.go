package exec

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type pendingLaunchRunner struct {
	*bgCloseTestRunner
	outcome chan error
}

func (r *pendingLaunchRunner) Start(context.Context, runner.ProcessSpec) error {
	return <-r.outcome
}

func holdBackgroundLaunch(t *testing.T, owner *Tool, run *pendingLaunchRunner) <-chan error {
	t.Helper()
	env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	started := make(chan error, 1)
	go func() {
		_, err := owner.Run(t.Context(), tool.Call{ID: "late", Args: jsontext.Value(`{"command":"work","background":true}`)}, env)
		started <- err
	}()
	synctest.Wait()
	return started
}

func TestExecCloseRetainsALaunchPastTheStopDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := NewJobTable()
		owner, other := NewWithJobs(jobs), NewWithJobs(jobs)
		run := &pendingLaunchRunner{newBGCloseTestRunner(false), make(chan error, 1)}
		started := holdBackgroundLaunch(t, owner, run)
		if err := other.Close(); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("shutdown with an unresolved start = %v, want a deadline error", err)
		}
		if run.signalCount("late") != 0 {
			t.Error("shutdown signaled a job before launch")
		}
		run.outcome <- nil
		if err := <-started; !errors.Is(err, context.Canceled) {
			t.Errorf("late start reported a running job after shutdown: %v", err)
		}
		if out := backgroundState(t, run, "late"); out.Exit == nil {
			t.Errorf("late job outlived shutdown: %+v", out)
		}
		env := tool.Env{Runner: run.bgCloseTestRunner, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
		if res, err := owner.Run(t.Context(), tool.Call{ID: "new", Args: jsontext.Value(`{"command":"work","background":true}`)}, env); err == nil || res.OK {
			t.Errorf("shared table accepted another launch after shutdown: %+v, %v", res, err)
		}
	})
}

func TestExecStopCannotClaimARejectedLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := NewJobTable()
		owner, other := NewWithJobs(jobs), NewWithJobs(jobs)
		run := &pendingLaunchRunner{newBGCloseTestRunner(false), make(chan error, 1)}
		env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
		started := holdBackgroundLaunch(t, owner, run)
		if list := mustExecCall(t, other, env, "list", `{"action":"list"}`); strings.Contains(string(list.Output), "late") {
			t.Error("a reserved ID appeared as a running job")
		}
		stopped := make(chan error, 1)
		go func() {
			_, err := other.Run(t.Context(), tool.Call{ID: "stop", Args: jsontext.Value(`{"action":"stop","job_id":"late"}`)}, env)
			stopped <- err
		}()
		synctest.Wait()
		rejected := errors.New("launch rejected")
		run.outcome <- rejected
		if err := <-started; !errors.Is(err, rejected) {
			t.Errorf("launch failure = %v, want rejection", err)
		}
		if err := <-stopped; err == nil || errors.Is(err, rejected) || run.signalCount("late") != 0 {
			t.Errorf("stop claimed a job that never started: err=%v signals=%d", err, run.signalCount("late"))
		}
	})
}

func TestExecCloseJoinsAnExplicitStop(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{name: "exit confirmed"},
		{name: "no exit record", want: errNoExit},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkExplicitStopOnClose(t, test.want)
			})
		})
	}
}

func checkExplicitStopOnClose(t *testing.T, want error) {
	jobs := NewJobTable()
	first, second := NewWithJobs(jobs), NewWithJobs(jobs)
	run := newBGCloseTestRunner(want != nil)
	env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	mustExecCall(t, first, env, "live", `{"command":"work","background":true}`)
	stopped := make(chan error, 1)
	go func() {
		_, err := first.Run(t.Context(), tool.Call{ID: "stop", Args: jsontext.Value(`{"action":"stop","job_id":"live"}`)}, env)
		stopped <- err
	}()
	synctest.Wait()
	if err := second.Close(); !errors.Is(err, want) {
		t.Errorf("Close = %v, want %v", err, want)
	}
	if out := backgroundState(t, run, "live"); (out.Exit == nil) != (want != nil) {
		t.Errorf("unexpected job state after close: %+v, stop error %v", out, want)
	}
	if err := <-stopped; !errors.Is(err, want) {
		t.Errorf("explicit stop = %v, want %v", err, want)
	}
	if err := first.Close(); err != nil {
		t.Errorf("consumed stop failure repeated: %v", err)
	}
}

func TestExecCloseCannotClaimSuccessWhileAStopAwaitsLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := NewJobTable()
		owner, other := NewWithJobs(jobs), NewWithJobs(jobs)
		run := &pendingLaunchRunner{newBGCloseTestRunner(false), make(chan error, 1)}
		started := holdBackgroundLaunch(t, owner, run)
		env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
		call := tool.Call{ID: "stop", Args: jsontext.Value(`{"action":"stop","job_id":"late"}`)}
		if _, err := other.Run(t.Context(), call, env); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("unresolved stop: %v, want a deadline error", err)
		}
		if err := owner.Close(); err == nil {
			t.Error("shutdown reported success before the admitted start settled")
		}
		run.outcome <- nil
		synctest.Wait()
		if err := other.Close(); err == nil {
			t.Error("shutdown reported success while the late job was still stopping")
		}
		if err := <-started; !errors.Is(err, context.Canceled) {
			t.Errorf("late launch = %v, want cancellation", err)
		}
		if err := other.Close(); err != nil {
			t.Errorf("resolved shutdown still reports failure: %v", err)
		}
		if out := backgroundState(t, run, "late"); out.Exit == nil {
			t.Errorf("job outlived confirmed shutdown: %+v", out)
		}
	})
}
