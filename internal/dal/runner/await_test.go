package runner

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type aliveRunner struct {
	Runner
	onRead func()
}

func (r *aliveRunner) Read(_ context.Context, _ string, _ int64) (Output, error) {
	if r.onRead != nil {
		r.onRead()
	}
	return Output{Alive: true}, nil
}

type exitedRunner struct {
	Runner
}

func (r *exitedRunner) Read(context.Context, string, int64) (Output, error) {
	return Output{Exit: &Exit{Code: 0}}, nil
}

func TestStopAndAwaitExitUsesRedialUntilExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fresh := &killRecorder{}
		dead := &deadStopRunner{stopFake: &stopFake{sigErr: errRemoteClosed}, fresh: fresh}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		started := time.Now()
		if err := StopAndAwaitExit(ctx, dead, "interrupted", 5*time.Second); err != nil {
			t.Fatalf("fresh runner recorded exit after KILL: %v", err)
		}
		if !slices.Equal(fresh.signals, []Signal{SignalTerm, SignalKill}) || time.Since(started) < 5*time.Second {
			t.Fatalf("fresh runner saw %v over %v, want TERM and five seconds of grace before KILL", fresh.signals, time.Since(started))
		}
	})
}

func TestAwaitExitReturnsNilWhenExitArrivesFirst(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	err := AwaitExit(ctx, &exitedRunner{}, "p1", time.Minute)
	if err != nil {
		t.Fatalf("AwaitExit error = %v, want nil", err)
	}
}

func TestAwaitExitEndsWithTheCallerContext(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	r := &aliveRunner{onRead: func() { cancel(context.Canceled) }}
	err := AwaitExit(ctx, r, "p1", time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("AwaitExit error = %v, want the caller's cancel cause", err)
	}
	if errors.Is(err, ErrExitTimeout) {
		t.Fatalf("AwaitExit reported a grace timeout after the caller cancelled: %v", err)
	}
}

func TestAwaitExitReportsTimeout(t *testing.T) {
	r := &aliveRunner{}
	err := AwaitExit(t.Context(), r, "p1", 50*time.Millisecond)
	if !errors.Is(err, ErrExitTimeout) {
		t.Fatalf("AwaitExit error = %v, want ErrExitTimeout", err)
	}
}

type pagedAwaitRunner struct {
	Runner
	offsets []int64
	limits  []int64
}

func (r *pagedAwaitRunner) ReadPage(_ context.Context, _ string, offset, limit int64) (Output, error) {
	r.offsets = append(r.offsets, offset)
	r.limits = append(r.limits, limit)
	if offset == 0 {
		return Output{Data: bytes.Repeat([]byte("a"), int(MaxProcessPageBytes)), Next: MaxProcessPageBytes}, nil
	}
	return Output{Data: []byte("tail"), Next: offset + 4, Exit: &Exit{Code: 0}}, nil
}

func TestAwaitExitAdvancesPageOffset(t *testing.T) {
	r := &pagedAwaitRunner{}
	if err := AwaitExit(t.Context(), r, "p1", time.Second); err != nil {
		t.Fatalf("AwaitExit error = %v, want nil", err)
	}
	wantOffsets := []int64{0, MaxProcessPageBytes}
	if !slices.Equal(r.offsets, wantOffsets) {
		t.Fatalf("offsets = %v, want %v", r.offsets, wantOffsets)
	}
	wantLimits := []int64{MaxProcessPageBytes, MaxProcessPageBytes}
	if !slices.Equal(r.limits, wantLimits) {
		t.Fatalf("limits = %v, want %v", r.limits, wantLimits)
	}
}
