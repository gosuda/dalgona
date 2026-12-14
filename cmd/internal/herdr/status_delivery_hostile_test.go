package herdr

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

func TestConcurrentStatusCannotRegressAfterFailedReport(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	resume := make(chan struct{})
	f.hold = func(ctx context.Context, args []string) error {
		if flagValue(args, "--seq") != seqArg(0) {
			return nil
		}
		select {
		case <-resume:
			return os.ErrNotExist
		case <-ctx.Done():
			t.Error("status producers waited for the first report")
			return ctx.Err()
		}
	}
	s := f.setup(Dal)
	s.limit = 5 * time.Second
	runTUI(t, s, func(opts app.TUIOptions) {
		defer close(resume)
		opts.OnStatus(app.Status{ThreadID: "first", State: "running"})
		f.waitCalls(t, 1)
		var producers sync.WaitGroup
		for n := range uint64(128) {
			state := "running"
			if n == 127 {
				state = "awaiting approval"
			}
			producers.Go(func() {
				opts.OnStatus(app.Status{ThreadID: "second", Seq: n, State: state})
			})
		}
		producers.Wait()
		opts.OnStatus(app.Status{ThreadID: "second", Seq: 126, State: "awaiting input"})
	})
	requireApprovalThenRelease(t, f.snapshot())
}

func requireApprovalThenRelease(t *testing.T, calls [][]string) {
	t.Helper()
	if len(calls) != 3 || flagValue(calls[1], "--message") != "Approval required" || flagValue(calls[1], "--agent-session-id") != "second" || calls[2][1] != "release-agent" {
		t.Fatalf("want newest approval then release after failed report, got %s", formatArgv(calls))
	}
	for i, call := range calls {
		if got := flagValue(call, "--seq"); got != seqArg(int64(i)) {
			t.Fatalf("call %d sequence %s, want %s", i, got, seqArg(int64(i)))
		}
	}
}
