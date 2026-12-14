package herdr

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

func TestHerdrCommandExpiresAfterFiveSeconds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHerdr()
		f.hold = holdUntilDone("report-agent")
		s := f.setup(Dal)
		s.limit = callLimit
		runTUI(t, s, func(opts app.TUIOptions) {
			start := time.Now()
			opts.OnStatus(app.Status{ThreadID: "first"})
			f.waitCalls(t, 1)
			opts.OnStatus(app.Status{ThreadID: "second"})
			f.waitCalls(t, 2)
			if elapsed := time.Since(start); elapsed != 5*time.Second {
				t.Errorf("next report started after %v, want 5s", elapsed)
			}
		})
	})
}

func TestHerdrDrainAndReleaseHaveSeparateFiveSecondBudgets(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHerdr()
		start := time.Now()
		var released time.Duration
		f.hold = func(ctx context.Context, args []string) error {
			if args[1] == "release-agent" {
				released = time.Since(start)
			}
			<-ctx.Done()
			return ctx.Err()
		}
		s := f.setup(Dalgona)
		s.limit = callLimit
		runTUI(t, s, func(opts app.TUIOptions) {
			opts.OnStatus(app.Status{ThreadID: "first"})
			f.waitCalls(t, 1)
			opts.OnStatus(app.Status{ThreadID: "second"})
			opts.OnStatus(app.Status{ThreadID: "third"})
		})
		if elapsed := time.Since(start) - released; released != 5*time.Second || elapsed != 5*time.Second {
			t.Errorf("drain took %v and release took %v, want 5s each", released, elapsed)
		}
	})
}
