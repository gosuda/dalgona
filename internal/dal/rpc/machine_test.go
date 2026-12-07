package rpc

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

const (
	machineTestLimit = 32
	machineAtLimit   = `{"version":1,"action":"1234567"}`
)

type machineRefusal struct {
	name     string
	wire     string
	wantErr  string
	wantIs   error
	consumed int
}

func (c machineRefusal) check(t *testing.T) {
	t.Helper()
	reader := strings.NewReader(c.wire)
	var req MachineRequest
	err := ReadMachineFrame(reader, machineTestLimit, &req)
	if err == nil || err.Error() != c.wantErr {
		t.Errorf("%s: error = %v, want %q", c.name, err, c.wantErr)
	}
	if c.wantIs != nil && !errors.Is(err, c.wantIs) {
		t.Errorf("%s: error %v does not wrap %v", c.name, err, c.wantIs)
	}
	if consumed := len(c.wire) - reader.Len(); consumed != c.consumed {
		t.Errorf("%s: read %d bytes, want %d", c.name, consumed, c.consumed)
	}
}

func TestReadMachineFrameRefusesMalformedFrames(t *testing.T) {
	for _, c := range []machineRefusal{
		{"no size", "", "read machine frame size: EOF", io.EOF, 0},
		{"half a size", "\x00", "read machine frame size: unexpected EOF", io.ErrUnexpectedEOF, 1},
		{"empty frame", "\x00\x00{}", "machine frame exceeds its size limit or is empty", nil, 2},
		{"one byte over the limit", "\x00\x21" + machineAtLimit + " ", "machine frame exceeds its size limit or is empty", nil, 2},
		{"largest size", "\xff\xff" + machineAtLimit, "machine frame exceeds its size limit or is empty", nil, 2},
		{"truncated body", "\x00\x20" + machineAtLimit[:31], "read machine frame: unexpected EOF", io.ErrUnexpectedEOF, 33},
		{"unknown member", "\x00\x20" + `{"version":1,"unknownMember":12}`, "invalid machine frame", nil, 34},
		{"not an object", "\x00\x02[]", "invalid machine frame", nil, 4},
		{"malformed JSON", "\x00\x03{\"a", "invalid machine frame", nil, 5},
	} {
		c.check(t)
	}
}

func TestReadMachineFrameAcceptsFrameAtItsLimit(t *testing.T) {
	if len(machineAtLimit) != machineTestLimit {
		t.Fatalf("fixture holds %d bytes, want %d", len(machineAtLimit), machineTestLimit)
	}
	reader := strings.NewReader("\x00\x20" + machineAtLimit + "next")
	var req MachineRequest
	if err := ReadMachineFrame(reader, machineTestLimit, &req); err != nil || req != (MachineRequest{Version: 1, Action: "1234567"}) {
		t.Fatalf("frame at the limit = %+v, %v", req, err)
	}
	if reader.Len() != len("next") {
		t.Fatalf("a frame at the limit left %d bytes, want the 4 bytes after it", reader.Len())
	}
}

func TestWriteMachineFrameRefusesBodyOverSixteenBitSize(t *testing.T) {
	var wire bytes.Buffer
	largest := MachineRequest{Version: 1, Action: strings.Repeat("a", 65535-len(`{"version":1,"action":""}`))}
	if err := WriteMachineFrame(&wire, largest); err != nil {
		t.Fatalf("a body of 65535 bytes was refused: %v", err)
	}
	if wire.Len() != 2+65535 || wire.Bytes()[0] != 0xff || wire.Bytes()[1] != 0xff {
		t.Fatalf("largest frame wrote %d bytes with size % x", wire.Len(), wire.Bytes()[:2])
	}
	wire.Reset()
	largest.Action += "a"
	if err := WriteMachineFrame(&wire, largest); err == nil || err.Error() != "invalid machine frame" || wire.Len() != 0 {
		t.Fatalf("a body of 65536 bytes returned %v and wrote %d bytes", err, wire.Len())
	}
}

func answerMachine(t *testing.T, peer net.Conn, reply string) <-chan []byte {
	t.Helper()
	got := make(chan []byte, 1)
	go func() {
		defer close(got)
		head := make([]byte, 3)
		if _, err := io.ReadFull(peer, head); err != nil {
			return
		}
		body := make([]byte, int(head[1])<<8|int(head[2]))
		if _, err := io.ReadFull(peer, body); err != nil {
			return
		}
		if _, err := peer.Write([]byte(reply)); err != nil {
			return
		}
		got <- append(head[:1], body...)
	}()
	return got
}

func TestExchangeMachineRefusesReplyOfAnotherVersion(t *testing.T) {
	cases := []struct {
		reply   string
		want    MachineReply
		wantErr string
	}{
		{"\x00\x1e" + `{"version":1,"machineId":"m1"}`, MachineReply{Version: 1, MachineID: "m1"}, ""},
		{"\x00\x1e" + `{"version":2,"machineId":"m1"}`, MachineReply{}, "unsupported daemon machine protocol; update the daemon"},
		{"\x00\x1e" + `{"version":0,"machineId":"m1"}`, MachineReply{}, "unsupported daemon machine protocol; update the daemon"},
		{"\x00\x12" + `{"machineId":"m1"}`, MachineReply{}, "unsupported daemon machine protocol; update the daemon"},
		{"\x00\x2c" + `{"version":1,"machineId":"m1","future":true}`, MachineReply{}, "invalid machine frame"},
	}
	for _, c := range cases {
		left, right := net.Pipe()
		if err := right.SetDeadline(time.Now().Add(waitLimit)); err != nil {
			t.Fatal(err)
		}
		sent := answerMachine(t, right, c.reply)
		reply, err := ExchangeMachine(t.Context(), left, MachineRequest{Version: 9, Action: MachineIdentity})
		if (err == nil) != (c.wantErr == "") || (err != nil && err.Error() != c.wantErr) {
			t.Errorf("%q: error = %v, want %q", c.reply, err, c.wantErr)
		}
		if reply.Version != c.want.Version || reply.MachineID != c.want.MachineID {
			t.Errorf("%q: reply = %+v, want %+v", c.reply, reply, c.want)
		}
		if request := <-sent; string(request) != "\x00"+`{"version":1,"action":"identity"}` {
			t.Errorf("%q: client sent %q, want the zero preface and a version 1 identity request", c.reply, request)
		}
		_ = left.Close()
		_ = right.Close()
	}
}
