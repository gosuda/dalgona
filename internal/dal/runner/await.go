package runner

import (
	"context"
	"errors"
	"time"
)

var ErrExitTimeout = errors.New("subprocess did not exit")

const exitPoll = 20 * time.Millisecond

func StopAndAwaitExit(ctx context.Context, r Runner, id string, grace time.Duration) error {
	ctx = context.WithoutCancel(ctx)
	term, cancel := context.WithTimeout(ctx, time.Second)
	stop, release, resend := stopTarget(term, r, id)
	cancel()
	defer release()
	if resend {
		signalForExit(ctx, stop, id, SignalTerm)
	}
	exited := AwaitExit(ctx, stop, id, grace) == nil
	if resend || !exited {
		signalForExit(ctx, stop, id, SignalKill)
	}
	if exited {
		return nil
	}
	return AwaitExit(ctx, stop, id, time.Second)
}

func signalForExit(ctx context.Context, r Runner, id string, signal Signal) {
	op, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = r.Signal(op, id, signal)
}

func AwaitExit(ctx context.Context, r Runner, id string, grace time.Duration) error {
	waitCtx, cancel := context.WithTimeoutCause(ctx, grace, ErrExitTimeout)
	defer cancel()
	var offset int64
	var lastErr error
	for {
		out, err := ReadProcessPage(waitCtx, r, id, offset, MaxProcessPageBytes)
		if err == nil {
			if out.Exit != nil {
				return nil
			}
			prev := offset
			offset = nextOffset(offset, out)
			if int64(len(out.Data)) == MaxProcessPageBytes && offset > prev {
				continue
			}
		}
		if waitCtx.Err() != nil {
			return awaitTimeoutError(ctx, lastErr)
		}
		lastErr = err
		if sleepAwaitPoll(waitCtx) != nil {
			return awaitTimeoutError(ctx, lastErr)
		}
	}
}

func awaitTimeoutError(ctx context.Context, lastErr error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return errors.Join(ErrExitTimeout, lastErr)
}

func sleepAwaitPoll(ctx context.Context) error {
	timer := time.NewTimer(exitPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
