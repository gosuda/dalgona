package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestNativeSlowSubscriptionClosesTheConnection(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	var captured atomic.Pointer[server]
	serverEnd, clientEnd := net.Pipe()
	c := newNativeClient(t, clientEnd)
	served := make(chan error, 1)
	go func() {
		served <- ServeWith(t.Context(), serverEnd, r.host, ServeOptions{Extensions: map[string]Extension{
			"test/server": func(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
				s, _ := ctx.Value(serverKey{}).(*server)
				captured.Store(s)
				return jsontext.Value("{}"), nil
			},
		}})
	}()
	t.Cleanup(func() { _ = clientEnd.Close() })
	c.negotiate()
	threadID := c.startThread(r)
	c.ok("test/server", map[string]any{}, nil)
	s := captured.Load()
	s.mu.Lock()
	w := s.watches[threadID]
	s.mu.Unlock()
	thread, err := r.host.Resume(t.Context(), threadID)
	if err != nil || w == nil || w.overflowed == nil {
		t.Fatalf("thread %s: watch %v, resume error %v, want a seeded native watch", threadID, w, err)
	}
	events, _ := burstOfEvents(6000)
	st := servedThread{thread: thread, server: s, watch: w}
	st.overflow(t, events)
	if !w.overflowed() {
		t.Fatal("the slow seeded subscription closed without the overflow flag")
	}
	select {
	case serveErr := <-served:
		_ = serveErr
	case <-time.After(waitLimit):
		t.Fatal("the server kept the native connection open after its subscription overflowed")
	}
	if status, statusErr := thread.Status(); statusErr != nil || status.Subscribers != 0 {
		t.Fatalf("after the closure: status %+v, error %v, want no subscriber", status, statusErr)
	}
}
