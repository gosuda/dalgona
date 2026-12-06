package rpc

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func requestLineOfSize(t *testing.T, size int) []byte {
	t.Helper()
	const head, tail = `{"id":7,"method":"probe","params":{"pad":"`, `"}}` + "\n"
	line := []byte(head + strings.Repeat("a", size-len(head)-len(tail)) + tail)
	if len(line) != size {
		t.Fatalf("built a line of %d bytes, want %d", len(line), size)
	}
	return line
}

func serveCounted(t *testing.T) (net.Conn, *atomic.Int32) {
	t.Helper()
	left, right := net.Pipe()
	var dispatched atomic.Int32
	server := NewConn(t.Context(), left, func(context.Context, string, jsontext.Value) (jsontext.Value, error) {
		dispatched.Add(1)
		return jsontext.Value(`{}`), nil
	})
	closeRPCPair(t, server, right)
	if err := right.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	return right, &dispatched
}

func TestRequestLineOfSixteenMebibytesIsDispatched(t *testing.T) {
	right, dispatched := serveCounted(t)
	line := requestLineOfSize(t, 16777216)
	written := make(chan error, 1)
	go func() {
		_, err := right.Write(line)
		written <- err
	}()
	reply, err := readEnvelope(bufio.NewReader(right))
	if err != nil {
		t.Fatalf("no reply to a request line of 16 MiB: %v", err)
	}
	if string(reply.ID) != "7" || string(reply.Result) != "{}" || reply.Error != nil {
		t.Fatalf("reply = id %s result %s error %+v", reply.ID, reply.Result, reply.Error)
	}
	if err := <-written; err != nil {
		t.Fatalf("write of the 16 MiB line: %v", err)
	}
	if got := dispatched.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

func TestRequestLineOverSixteenMebibytesClosesWithoutDispatch(t *testing.T) {
	right, dispatched := serveCounted(t)
	line := requestLineOfSize(t, 16777217)
	written := make(chan error, 1)
	go func() {
		_, err := right.Write(line)
		written <- err
	}()
	answer, err := io.ReadAll(right)
	if err != nil || len(answer) != 0 {
		t.Fatalf("server answered %q, %v to an over-long line, want a silent close", answer, err)
	}
	if err := <-written; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write of the over-long line returned %v, want a closed pipe", err)
	}
	if got := dispatched.Load(); got != 0 {
		t.Fatalf("handler ran %d times for an over-long line", got)
	}
}
