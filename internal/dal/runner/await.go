package runner

import (
	"context"
	"errors"
	"time"
)

var ErrExitTimeout = errors.New("subprocess did not exit")

const exitPoll = 20 * time.Millisecond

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
