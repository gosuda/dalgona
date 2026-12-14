package exec

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type refusedTermRunner struct {
	*bgCloseTestRunner
}

func (r refusedTermRunner) Signal(ctx context.Context, id string, signal runner.Signal) error {
	if signal == runner.SignalTerm {
		return fs.ErrPermission
	}
	return r.bgCloseTestRunner.Signal(ctx, id, signal)
}

func TestCloseRetainsSignalFailureAfterExpiryFinishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := refusedTermRunner{newBGCloseTestRunner(false)}
		env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
		et := New()
		mustExecCall(t, et, env, "expired", `{"command":"sleep 30","background":true,"lease_ms":50}`)
		time.Sleep(49 * time.Millisecond)
		synctest.Wait()
		if n := run.signalCount("expired"); n != 0 {
			t.Fatalf("before lease expiry: KILL signals = %d", n)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if n := run.signalCount("expired"); n != 1 {
			t.Fatalf("at lease expiry: KILL signals = %d", n)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if n := run.signalCount("expired"); n != 1 {
			t.Fatalf("after lease expiry: KILL signals = %d", n)
		}
		if err := et.Close(); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("Close lost expiry TERM failure after KILL: %v", err)
		}
		if err := et.Close(); err != nil {
			t.Fatalf("second Close replayed a consumed error: %v", err)
		}
	})
}

type delayedTermFailure struct {
	*bgCloseTestRunner
	delay   time.Duration
	failure error
}

func (r delayedTermFailure) Signal(ctx context.Context, id string, signal runner.Signal) error {
	if signal == runner.SignalTerm {
		time.Sleep(r.delay)
		return r.failure
	}
	return r.bgCloseTestRunner.Signal(ctx, id, signal)
}

func TestCloseReportsBothExpiryFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		delayA, delayB time.Duration
		first, second  string
	}{
		{"forward", 0, time.Millisecond, "job a", "job b"},
		{"reverse", time.Millisecond, 0, "job b", "job a"},
		{"during close", 200 * time.Millisecond, 0, "job b", "job a"},
		{"both pending by id", 300 * time.Millisecond, 200 * time.Millisecond, "job a", "job b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				et := New()
				a, b := errors.New("job a"), errors.New("job b")
				env := tool.Env{Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
				env.Runner = delayedTermFailure{newBGCloseTestRunner(false), tc.delayA, a}
				mustExecCall(t, et, env, "a", `{"command":"sleep 30","background":true,"lease_ms":50}`)
				env.Runner = delayedTermFailure{newBGCloseTestRunner(false), tc.delayB, b}
				mustExecCall(t, et, env, "b", `{"command":"sleep 30","background":true,"lease_ms":50}`)
				time.Sleep(200 * time.Millisecond)
				synctest.Wait()
				err := et.Close()
				if !errors.Is(err, a) || !errors.Is(err, b) {
					t.Fatalf("Close err = %v, want both expiry failures", err)
				}
				assertExpiryOrder(t, err.Error(), tc.first, tc.second)
				if err := et.Close(); err != nil {
					t.Fatalf("second Close replayed expiry failures: %v", err)
				}
			})
		})
	}
}

func assertExpiryOrder(t *testing.T, text, first, second string) {
	t.Helper()
	if strings.Count(text, first) != 1 || strings.Count(text, second) != 1 || strings.Index(text, first) >= strings.Index(text, second) {
		t.Fatalf("Close err = %s, want %s then %s once each", text, first, second)
	}
}
