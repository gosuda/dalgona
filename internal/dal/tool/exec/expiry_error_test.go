package exec

import (
	"context"
	"errors"
	"io/fs"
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
