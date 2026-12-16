package rpc

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type dispatchProbe struct {
	mu      sync.Mutex
	methods []string
	entered chan struct{}
	release chan struct{}
	reqCtx  context.Context
}

func (h *dispatchProbe) Notification(method string, params jsontext.Value) {
	h.mu.Lock()
	h.methods = append(h.methods, method)
	h.mu.Unlock()
}

func (h *dispatchProbe) Request(ctx context.Context, method string, params jsontext.Value) (any, error) {
	h.mu.Lock()
	h.reqCtx = ctx
	h.mu.Unlock()
	close(h.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.release:
		return map[string]string{"decision": "accept"}, nil
	}
}

func (h *dispatchProbe) saw(method string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.methods, method)
}

func (h *dispatchProbe) ctxErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reqCtx == nil {
		return nil
	}
	select {
	case <-h.reqCtx.Done():
		return h.reqCtx.Err()
	default:
		return nil
	}
}

func writeLine(t *testing.T, c net.Conn, v any) {
	t.Helper()
	line, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

type delayedNotifications struct {
	*dispatchProbe
	unblock chan struct{}
}

func (h delayedNotifications) Notification(string, jsontext.Value) { <-h.unblock }

func TestQueuedClientRequestKeepsItsWireReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		left, right := net.Pipe()
		defer left.Close()
		probe := &dispatchProbe{entered: make(chan struct{}), release: make(chan struct{})}
		gate := make(chan struct{})
		client := Dial(WithOrderedRequests(t.Context()), right, delayedNotifications{dispatchProbe: probe, unblock: gate})
		defer client.Close()
		writeLine(t, left, envelope{JSONRPC: "2.0", Method: "turn/started", Params: jsontext.Value(`{}`)})
		sent := time.Now()
		writeLine(t, left, envelope{JSONRPC: "2.0", ID: jsontext.Value(`"offer"`), Method: "item/tool/requestUserInput", Params: jsontext.Value(`{}`)})
		synctest.Wait()
		time.Sleep(3 * time.Second)
		close(gate)
		<-probe.entered
		received := ClientRequestTime(probe.reqCtx)
		close(probe.release)
		if !received.Equal(sent) {
			t.Fatalf("client request receipt: got %v, want %v", received, sent)
		}
		if time.Since(received) != 3*time.Second {
			t.Fatalf("elapsed queue time: got %v, want %v", time.Since(received), 3*time.Second)
		}
	})
}

func TestClientServerRequestsDoNotBlockNotifications(t *testing.T) {
	left, right := net.Pipe()
	h := &dispatchProbe{entered: make(chan struct{}), release: make(chan struct{})}
	client := Dial(t.Context(), right, h)
	t.Cleanup(func() { _ = client.Close() })
	writeLine(t, left, envelope{JSONRPC: "2.0", ID: jsontext.Value(`"req-1"`), Method: "item/commandExecution/requestApproval", Params: jsontext.Value(`{"threadId":"t"}`)})
	select {
	case <-h.entered:
	case <-time.After(waitLimit):
		t.Fatal("server request never reached the handler")
	}
	writeLine(t, left, envelope{JSONRPC: "2.0", Method: "turn/started", Params: jsontext.Value(`{}`)})
	writeLine(t, left, envelope{JSONRPC: "2.0", Method: "thread/status/changed", Params: jsontext.Value(`{}`)})
	deadline := time.Now().Add(waitLimit)
	for !h.saw("turn/started") || !h.saw("thread/status/changed") {
		if time.Now().After(deadline) {
			t.Fatal("notifications stopped while a server request was open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	writeLine(t, left, envelope{JSONRPC: "2.0", Method: "serverRequest/resolved", Params: jsontext.Value(`{"threadId":"t","requestId":"req-1"}`)})
	resolved := time.Now().Add(waitLimit)
	for h.ctxErr() == nil {
		if time.Now().After(resolved) {
			t.Fatal("server request context survived its resolved notification")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(h.release)
}

func TestResolvedInsideNativeEnvelopeCancelsOnlyTheMatchingRequest(t *testing.T) {
	left, right := net.Pipe()
	h := &dispatchProbe{entered: make(chan struct{}), release: make(chan struct{})}
	client := Dial(t.Context(), right, h)
	t.Cleanup(func() { _ = client.Close() })
	header := `{"method":"item/commandExecution/requestApproval","details":{"requestId":"req-1","total":"16","digest":"d"},"dalgonaEvent":{"streamId":"s1","ordinal":"1","threadId":"t"}}`
	writeLine(t, left, envelope{JSONRPC: "2.0", ID: jsontext.Value(`"req-1"`), Method: "dalgona/request", Params: jsontext.Value(header)})
	select {
	case <-h.entered:
	case <-time.After(waitLimit):
		t.Fatal("server request never reached the handler")
	}
	for _, params := range []string{
		`{"streamId":"s1","firstOrdinal":"2","lastOrdinal":"2","threadId":"t","method":"serverRequest/resolved","params":{"threadId":"t","requestId":"req-2"}}`,
		`{"streamId":"s1","firstOrdinal":"3","lastOrdinal":"3","threadId":"t","method":"item/started","params":{"threadId":"t","requestId":"req-1"}}`,
		`{"streamId":"s1","firstOrdinal":"4","lastOrdinal":"4","threadId":"t","method":"serverRequest/resolved"}`,
	} {
		writeLine(t, left, envelope{JSONRPC: "2.0", Method: "dalgona/event", Params: jsontext.Value(params)})
	}
	writeLine(t, left, envelope{JSONRPC: "2.0", Method: "turn/started", Params: jsontext.Value(`{}`)})
	deadline := time.Now().Add(waitLimit)
	for !h.saw("turn/started") {
		if time.Now().After(deadline) {
			t.Fatal("the notification after the unrelated envelopes never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := h.ctxErr(); err != nil {
		t.Fatalf("an envelope that does not resolve req-1 cancelled its context: %v", err)
	}
	resolved := `{"streamId":"s1","firstOrdinal":"5","lastOrdinal":"5","threadId":"t","method":"serverRequest/resolved","params":{"threadId":"t","requestId":"req-1"}}`
	writeLine(t, left, envelope{JSONRPC: "2.0", Method: "dalgona/event", Params: jsontext.Value(resolved)})
	deadline = time.Now().Add(waitLimit)
	for h.ctxErr() == nil {
		if time.Now().After(deadline) {
			t.Fatal("server request context survived its resolved notification inside a native envelope")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(h.release)
}
