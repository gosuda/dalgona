package rpcserver

import (
	"bufio"
	"bytes"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type framePeer struct {
	net.Conn
	reader *bufio.Reader
	served chan error
}

func openFramePeer(t *testing.T, r *rig) *framePeer {
	t.Helper()
	left, right := net.Pipe()
	p := &framePeer{right, bufio.NewReaderSize(right, 64), make(chan error, 1)}
	go func() {
		p.served <- ServeWith(t.Context(), left, r.host, ServeOptions{})
		close(p.served)
	}()
	t.Cleanup(func() { p.disconnect(t) })
	if err := right.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *framePeer) disconnect(t *testing.T) {
	t.Helper()
	_ = p.Close()
	if err := <-p.served; err != nil {
		t.Fatal(err)
	}
}

func (p *framePeer) sendFrame(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p, line); err != nil {
		t.Fatal(err)
	}
}

func (p *framePeer) receiveFrame(t *testing.T) message {
	t.Helper()
	line, err := p.reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var reply message
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func (p *framePeer) expectHome(t *testing.T, r *rig) {
	t.Helper()
	p.sendFrame(t, `{"id":73,"method":"initialize"}`+"\n")
	m := p.receiveFrame(t)
	if string(m.ID) != "73" || m.Error != nil || fieldOf(t, m.Result, "codexHome") != r.home {
		t.Fatalf("expected initialization for %q, got %+v", r.home, m)
	}
}

func assertFramedThreads(t *testing.T, r *rig, wantID string) {
	t.Helper()
	var list rpc.ThreadListResponse
	r.connect().ok("thread/list", map[string]string{}, &list)
	if wantID == "" && len(list.Data) == 0 {
		return
	}
	if wantID == "" || len(list.Data) != 1 || list.Data[0].ID != wantID {
		t.Fatalf("other client sees %+v, want only %q", list.Data, wantID)
	}
}

func TestFrameCutAtEOFDoesNotCreateThread(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	p := openFramePeer(t, r)
	p.expectHome(t, r)
	p.sendFrame(t, `{"id":17,"method":"thread/start","params":{}`)
	p.disconnect(t)
	assertFramedThreads(t, r, "")
}

func TestFrameParseErrorPreservesSessionAndJournal(t *testing.T) {
	for name, fragment := range map[string]string{
		"invalidUTF8": "\"\xff\"},\"id\":17}",
		"truncated":   `"ok"},"id":`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, config.ApprovalYolo)
			p := openFramePeer(t, r)
			p.sendFrame(t, `{"method":"thread/start","params":{"extra":`+fragment+"\n")
			m := p.receiveFrame(t)
			if string(m.ID) != "null" || m.Error == nil || m.Error.Code != -32700 || len(m.Result) != 0 {
				t.Fatalf("want parse error with null id, got %+v", m)
			}
			p.expectHome(t, r)
			assertFramedThreads(t, r, "")
		})
	}
}

func TestFrameLimitCountsTerminatorBeforeThreadCreation(t *testing.T) {
	const limit = 16 << 20
	for _, size := range []int{limit - 1, limit, limit + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			r := newRig(t, config.ApprovalYolo)
			p := openFramePeer(t, r)
			const request = `{"id":37,"method":"thread/start","params":{}}`
			line := bytes.Repeat([]byte{' '}, size)
			copy(line, request)
			line[size-1] = '\n'
			_, err := p.Write(line)
			if size > limit {
				checkOversizeClose(t, p, err)
				assertFramedThreads(t, r, "")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertFramedThreads(t, r, p.startedThread(t))
		})
	}
}

func checkOversizeClose(t *testing.T, p *framePeer, writeErr error) {
	t.Helper()
	if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
		t.Fatal(writeErr)
	}
	if b, err := p.reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("want close without dispatch, got byte %x, error %v", b, err)
	}
	p.disconnect(t)
}

func (p *framePeer) startedThread(t *testing.T) string {
	t.Helper()
	reply, note := p.receiveFrame(t), p.receiveFrame(t)
	if reply.Method != "" {
		reply, note = note, reply
	}
	id := fieldOf(t, reply.Result, "thread", "id")
	if string(reply.ID) != "37" || id == "" || note.Method != "thread/started" || fieldOf(t, note.Params, "thread", "id") != id {
		t.Fatalf("expected matching thread response and event, got %+v %+v", reply, note)
	}
	return id
}

func TestFrameDeepUnknownParameterStillInitializes(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	p := openFramePeer(t, r)
	deep := strings.Repeat("[", 4096) + "0" + strings.Repeat("]", 4096)
	p.sendFrame(t, `{"id":41,"method":"initialize","params":{"extra":`+deep+"}}\n")
	m := p.receiveFrame(t)
	if string(m.ID) != "41" || m.Error != nil || fieldOf(t, m.Result, "codexHome") != r.home {
		t.Fatalf("deep unknown parameter changed initialization: %+v", m)
	}
}

func TestFrameBurstRoutesEveryReplyOnce(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	p := openFramePeer(t, r)
	var burst strings.Builder
	pending := make(map[string]bool)
	for id := range 128 {
		fmt.Fprintf(&burst, "{\"id\":%d,\"method\":\"initialize\"}\n", id)
		pending[strconv.Itoa(id)] = true
	}
	p.sendFrame(t, burst.String())
	for len(pending) > 0 {
		m := p.receiveFrame(t)
		if !pending[string(m.ID)] || m.Error != nil || fieldOf(t, m.Result, "codexHome") != r.home {
			t.Fatalf("duplicate, misrouted or failed response: %+v", m)
		}
		delete(pending, string(m.ID))
	}
}

func TestFrameStalledDeltaDoesNotBlockOtherClient(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	r.llm.push(llmReply{body: sseText(strings.Repeat("stream", 256))})
	slow := openFramePeer(t, r)
	slow.sendFrame(t, `{"id":37,"method":"thread/start","params":{}}`+"\n")
	id := slow.startedThread(t)
	slow.sendFrame(t, `{"id":38,"method":"turn/start","params":{"threadId":`+quoted(id)+`,"input":[{"type":"text","text":"go"}]}}`+"\n")
	for {
		prefix, err := slow.reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) && bytes.Contains(prefix, []byte("item/agentMessage/delta")) {
			break
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			t.Fatalf("waiting for streamed delta: %v", err)
		}
	}
	openFramePeer(t, r).expectHome(t, r)
}
