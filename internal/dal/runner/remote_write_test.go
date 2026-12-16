package runner

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func pauseAfterHandshake(t *testing.T, writer rpcWriter, msg rpcMessage, ready <-chan struct{}) {
	t.Helper()
	info, err := encodeInitialize()
	if err != nil {
		t.Error(err)
		return
	}
	if err := writeRPCResult(writer, msg.id, info); err != nil {
		t.Error(err)
		return
	}
	select {
	case <-ready:
	case <-t.Context().Done():
	}
}

func pausedSignalPeer(t *testing.T, ready <-chan struct{}) (*Remote, <-chan string) {
	t.Helper()
	client, server := net.Pipe()
	calls := make(chan string, 3)
	go serveFakeTerminal(server, func(writer rpcWriter, msg rpcMessage) {
		if msg.method == "initialize" {
			pauseAfterHandshake(t, writer, msg, ready)
			return
		}
		id, err := requireProcessID(msg.params)
		if err != nil {
			t.Error(err)
			return
		}
		calls <- id
		if err := writeRPCResult(writer, msg.id, emptyObject()); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, "paused", client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r, calls
}

func sendRemoteSignal(ctx context.Context, r *Remote, id string) <-chan error {
	result := make(chan error, 1)
	go func() { result <- r.Signal(ctx, id, SignalTerm) }()
	synctest.Wait()
	return result
}

func TestRemoteStopsWritingToAnUnresponsivePeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := pausedSignalPeer(t, make(chan struct{}))
		ctx, cancel := context.WithCancel(t.Context())
		done := sendRemoteSignal(ctx, r, "active")
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) || !errors.Is(err, errRemoteClosed) {
				t.Fatalf("interrupted write = %v, want cancellation and closed stream", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("interrupted write still owns the stream")
		}
		if err := r.Signal(t.Context(), "next", SignalTerm); !errors.Is(err, errRemoteClosed) {
			t.Fatalf("reused an unfinished frame: %v", err)
		}
	})
}

func TestRemoteWriteRetainsCancellationOnStreamLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := pausedSignalPeer(t, make(chan struct{}))
		ctx, cancel := context.WithCancel(t.Context())
		done := sendRemoteSignal(ctx, r, "interrupted")
		cancel()
		synctest.Wait()
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) || !errors.Is(err, errRemoteClosed) {
			t.Fatalf("concurrent interruption and stream close = %v, want both causes", err)
		}
	})
}

func TestRemoteDropsCanceledWaiterAndKeepsWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		r, calls := pausedSignalPeer(t, ready)
		first := sendRemoteSignal(t.Context(), r, "first")
		ctx, cancel := context.WithCancel(t.Context())
		queued := sendRemoteSignal(ctx, r, "withdrawn")
		cancel()
		synctest.Wait()
		select {
		case err := <-queued:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("queued request = %v, want cancellation", err)
			}
		default:
			t.Fatal("canceled request still waits for the writer")
		}
		close(ready)
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		if err := r.Signal(t.Context(), "next", SignalTerm); err != nil {
			t.Fatal(err)
		}
		if a, b := <-calls, <-calls; a != "first" || b != "next" {
			t.Fatalf("peer received %q then %q, want first then next", a, b)
		}
	})
}

func TestRemoteDisarmsShutdownAfterFrameDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		r, calls := pausedSignalPeer(t, ready)
		ctx, cancel := context.WithCancel(t.Context())
		active := sendRemoteSignal(ctx, r, "draining")
		cancel()
		synctest.Wait()
		close(ready)
		if err := <-active; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		<-time.After(2 * time.Second)
		if err := r.Signal(t.Context(), "later", SignalTerm); err != nil {
			t.Fatalf("completed frame left a shutdown armed: %v", err)
		}
		if a, b := <-calls, <-calls; a != "draining" || b != "later" {
			t.Fatalf("peer received %q then %q, want draining then later", a, b)
		}
	})
}
