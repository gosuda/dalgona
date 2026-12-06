package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSnapshotCutDropsASettledRequestBeforeItsRelease(t *testing.T) {
	left, right := net.Pipe()
	t.Cleanup(func() { _ = right.Close() })
	go func() { _, _ = io.Copy(io.Discard, right) }()
	s := &server{log: slog.New(slog.DiscardHandler), pending: map[string]context.CancelFunc{}, threads: map[string]string{}}
	s.conn = rpc.NewServerConn(t.Context(), left, func(context.Context, string, jsontext.Value) (jsontext.Value, error) { return nil, nil })
	s.conn.Start()
	t.Cleanup(func() { _ = s.conn.Close() })
	s.conn.OpenStream("stream-1", nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.pending["kept"] = cancel
	for _, id := range []string{"kept", "settled"} {
		go func() {
			_ = s.conn.CallID(ctx, id, "item/commandExecution/requestApproval", map[string]string{"threadId": "t1"}, nil)
		}()
	}
	deadline := time.Now().Add(waitLimit)
	for len(s.conn.PendingRequests("t1")) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the stream never held both requests")
		}
		time.Sleep(time.Millisecond)
	}
	cut, _ := s.conn.Cut("t1")
	got := s.unsettledRequests(cut.Requests)
	if len(got) != 1 || got[0].RequestID != "kept" {
		t.Fatalf("snapshot requests = %+v, want only the unsettled request kept", got)
	}
}
