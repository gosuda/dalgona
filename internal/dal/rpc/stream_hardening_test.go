package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestPushEventByteLimitPreservesExistingTail(t *testing.T) {
	q := newOutQueue()
	q.byteLimit = 200
	first := &queuedEvent{
		stream:  "s1",
		thread:  "t1",
		method:  "item/agentMessage/delta",
		first:   1,
		last:    1,
		base:    40,
		escaped: 80,
		delta:   queuedDelta{itemID: "i1", text: []byte("first")},
	}
	if err := q.pushEvent(first, nil); err != nil {
		t.Fatalf("first pushEvent failed: %v", err)
	}
	beforeBytes := q.bytes

	closed := false
	second := &queuedEvent{
		stream:  "s1",
		thread:  "t1",
		method:  "item/agentMessage/delta",
		first:   2,
		last:    2,
		base:    40,
		escaped: 120,
		delta:   queuedDelta{itemID: "i1", text: []byte("overflow")},
	}
	err := q.pushEvent(second, func() error {
		closed = true
		return nil
	})
	if !errors.Is(err, io.ErrShortBuffer) || !closed {
		t.Fatalf("overflow pushEvent = (%v, closed=%v), want io.ErrShortBuffer with closeFn", err, closed)
	}
	if len(q.items) != 1 || q.bytes != beforeBytes {
		t.Fatalf("queue mutated on refused pushEvent: len=%d bytes=%d want %d", len(q.items), q.bytes, beforeBytes)
	}
	tail := q.items[0].event
	if string(tail.delta.text) != "first" || tail.last != 1 || tail.escaped != 80 {
		t.Fatalf("existing tail mutated: text=%q last=%d escaped=%d", tail.delta.text, tail.last, tail.escaped)
	}
}

func TestPushEventAfterCloseReturnsClosedPipeWithoutCloseFn(t *testing.T) {
	q := newOutQueue()
	q.close()
	closeCalled := false
	event := &queuedEvent{
		stream:  "s1",
		thread:  "t1",
		method:  "item/agentMessage/delta",
		first:   1,
		last:    1,
		base:    40,
		escaped: 5,
		delta:   queuedDelta{itemID: "i1", text: []byte("hello")},
	}
	err := q.pushEvent(event, func() error {
		closeCalled = true
		return nil
	})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("pushEvent after close = %v, want io.ErrClosedPipe", err)
	}
	if closeCalled {
		t.Fatal("closeFn called on closed queue")
	}
}

func TestPublishDeltaRejectsOversizedEnvelopeBase(t *testing.T) {
	left, right := net.Pipe()
	server := NewConn(t.Context(), left, nil)
	closeRPCPair(t, server, right)
	go func() { _, _ = io.Copy(io.Discard, right) }()
	server.OpenStream("s1", nil)

	pad := strings.Repeat("p", EventEnvelopeLimit)
	raw := jsontext.Value(`{"threadId":"t1","itemId":"i1","delta":"x","extra":"` + pad + `"}`)
	_, err := server.Publish("t1", "item/agentMessage/delta", raw)
	if err == nil || !strings.Contains(err.Error(), "delta envelope overhead") {
		t.Fatalf("oversized delta base err = %v, want delta envelope overhead error", err)
	}
	select {
	case <-server.Done():
	case <-time.After(waitLimit):
		t.Fatal("oversized delta base did not abort connection")
	}
}

func TestPublishSpillRejectsOversizedReference(t *testing.T) {
	left, right := net.Pipe()
	server := NewConn(t.Context(), left, nil)
	closeRPCPair(t, server, right)
	go func() { _, _ = io.Copy(io.Discard, right) }()
	server.OpenStream("s1", func(_ string, _ uint64, _ jsontext.Value) (ContentReference, error) {
		return ContentReference{
			Source:    ContentSource{Kind: "live", StreamID: "s1"},
			ContentID: strings.Repeat("c", EventEnvelopeLimit),
			Field:     "params",
			Encoding:  "json",
			Total:     "1",
			Digest:    strings.Repeat("0", 64),
		}, nil
	})

	big := strings.Repeat("x", EventEnvelopeLimit)
	raw := jsontext.Value(`{"threadId":"t1","message":"` + big + `"}`)
	_, err := server.Publish("t1", "warning", raw)
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("spilled warning event exceeds")) {
		t.Fatalf("oversized spill ref err = %v, want spilled event size error", err)
	}
	select {
	case <-server.Done():
	case <-time.After(waitLimit):
		t.Fatal("oversized spill ref did not abort connection")
	}
}
