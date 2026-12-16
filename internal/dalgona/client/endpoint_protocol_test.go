package client

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTUIProfileUsesCodexHandshakeOnEveryGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := newRecorder()
		var initialized atomic.Int32
		spec := EndpointSpec{ID: "plain", Dial: func(ctx context.Context) (io.ReadWriteCloser, error) {
			near, far := net.Pipe()
			_ = rpc.NewConn(context.WithoutCancel(ctx), far, codexOnlyHandshake(t, &initialized))
			return near, nil
		}}
		set, err := NewEndpointSet(nil, []EndpointSpec{spec}, rec, ProtocolTUI)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = set.Close() }()
		for _, tc := range []tuiGenerationCase{
			{generation: 1, wantInitialized: 1},
			{generation: 2, wantInitialized: 2},
		} {
			tc.set = set
			tc.rec = rec
			tc.id = spec.ID
			tc.initialized = &initialized
			checkTUIProfileGeneration(t, tc)
		}
	})
}

type tuiGenerationCase struct {
	set             *EndpointSet
	rec             *recorder
	id              EndpointID
	generation      Generation
	wantInitialized int32
	initialized     *atomic.Int32
}

func checkTUIProfileGeneration(t *testing.T, c tuiGenerationCase) {
	t.Helper()
	if err := c.set.Connect(c.id); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	assertTUIProfileHandshake(t, c.rec.last(c.id), c.generation)
	if c.initialized.Load() != c.wantInitialized {
		t.Fatal("initialized notification missing or sent more than once")
	}
	if err := c.set.Disconnect(c.id); err != nil {
		t.Fatal(err)
	}
}

func assertTUIProfileHandshake(t *testing.T, change PhaseChange, generation Generation) {
	t.Helper()
	if change.Phase != PhaseConnected || change.Initialized.UserAgent != "dal/test" || change.Link.Generation != generation {
		t.Fatalf("expected initialized Codex-only generation: %+v", change)
	}
}

func codexOnlyHandshake(t *testing.T, initialized *atomic.Int32) rpc.Handler {
	return func(_ context.Context, method string, raw jsontext.Value) (jsontext.Value, error) {
		switch method {
		case "initialize":
			var params rpc.InitializeParams
			if err := json.Unmarshal(raw, &params); err != nil || params.Capabilities == nil || !params.Capabilities.StructuredAsk || params.Capabilities.DalgonaNative != nil {
				t.Errorf("TUI must request structured questions without native delivery: %+v (%v)", params.Capabilities, err)
			}
			return jsontext.Value(`{"userAgent":"dal/test","codexHome":"/home/dal","platformFamily":"unix","platformOs":"linux"}`), nil
		case "initialized":
			initialized.Add(1)
			return nil, nil
		default:
			t.Errorf("TUI sent a non-Codex handshake call: %q", method)
			return nil, &rpc.RPCError{Code: -32601, Message: "Method not found"}
		}
	}
}

type receivingObserver struct {
	*recorder
	entered  chan struct{}
	accepted chan struct{}
	answer   chan string
}

func (o *receivingObserver) Requested(ctx context.Context, link Link, method string, _ jsontext.Value) (any, error) {
	close(o.entered)
	select {
	case <-o.accepted:
		o.Notified(link, method, nil)
		rpc.Delivered(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case reply := <-o.answer:
		return reply, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestNativeHandoffOrdersDeliveryButNotTheAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		daemon := newFakeDaemon()
		defer close(daemon.hold)
		observer := &receivingObserver{
			recorder: newRecorder(),
			entered:  make(chan struct{}),
			accepted: make(chan struct{}),
			answer:   make(chan string, 1),
		}
		set := openSet(t, observer, EndpointSpec{ID: "work", Kind: EndpointDaemon, Dial: daemon.Dial})
		defer func() { _ = set.Close() }()
		if err := set.Connect("work"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		observer.link(t, "work")
		want := observer.eventLog()
		var got string
		var replies []string
		done := startServerQuestion(t, daemon.current(), &got, &replies)
		<-observer.entered
		daemon.notify(t, "test/after")
		synctest.Wait()
		if !slices.Equal(observer.eventLog(), want) {
			t.Fatalf("notification passed a pending handoff: %v", observer.eventLog())
		}
		close(observer.accepted)
		synctest.Wait()
		want = append(want, "work#1 test/question", "work#1 test/after")
		if !slices.Equal(observer.eventLog(), want) {
			t.Fatalf("before the answer, observed %v, want %v", observer.eventLog(), want)
		}
		observer.answer <- "good"
		if err := <-done; err != nil || got != "good" || !slices.Equal(replies, []string{"good"}) {
			t.Fatalf("reply %q, observed %q, error %v", got, replies, err)
		}
	})
}
