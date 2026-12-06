package rpcserver

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	json "encoding/json/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func detailsChunk(t *testing.T, c *nativeClient, params map[string]any) (rpc.ContentChunk, []byte) {
	t.Helper()
	var chunk rpc.ContentChunk
	c.ok("dalgona/request/details/read", params, &chunk)
	data, err := base64.StdEncoding.DecodeString(chunk.DataBase64)
	if err != nil {
		t.Fatal(err)
	}
	return chunk, data
}

func requestHeader(t *testing.T, request message) rpc.RequestDetails {
	t.Helper()
	var header rpc.RequestParams
	if err := json.Unmarshal(request.Params, &header); err != nil {
		t.Fatal(err)
	}
	return header.Details
}

func readAllDetails(t *testing.T, c *nativeClient, requestID string, total int) []byte {
	t.Helper()
	var whole []byte
	for offset := 0; offset < total; {
		chunk, part := detailsChunk(t, c, map[string]any{"requestId": requestID, "offset": strconv.Itoa(offset), "limit": 256 << 10})
		if chunk.Offset != strconv.Itoa(offset) || len(part) != min(256<<10, total-offset) || chunk.Next != strconv.Itoa(offset+len(part)) {
			t.Fatalf("read at %d = offset %s next %s with %d bytes", offset, chunk.Offset, chunk.Next, len(part))
		}
		whole = append(whole, part...)
		offset += len(part)
	}
	return whole
}

type pendingDetails struct {
	r       *rig
	owner   *nativeClient
	other   *nativeClient
	request message
	details rpc.RequestDetails
	command string
	total   int
}

func startLargeApproval(t *testing.T) pendingDetails {
	t.Helper()
	r := newRig(t, config.ApprovalAsk)
	owner := r.connectNative(ServeOptions{})
	threadID := owner.startThread(r)
	other := r.connectNative(ServeOptions{})
	other.ok("thread/resume", map[string]any{"threadId": threadID}, nil)
	command := "echo " + strings.Repeat("x", 300<<10)
	args, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	r.llm.push(llmReply{body: sseCall("call-exec", "exec", string(args))}, llmReply{body: sseText("done")})
	owner.ok("turn/start", prompt(threadID, "run it"), nil)
	request := awaitQuestionRequest(t, owner)
	details, otherDetails := requestHeader(t, request), requestHeader(t, awaitQuestionRequest(t, other))
	if otherDetails.RequestID != details.RequestID {
		t.Fatalf("subscribers got request ids %s and %s, want one pending request", details.RequestID, otherDetails.RequestID)
	}
	total, err := strconv.Atoi(details.Total)
	if err != nil || total <= 300<<10 {
		t.Fatalf("details total = %q, want more than 300 KiB", details.Total)
	}
	return pendingDetails{r: r, owner: owner, other: other, request: request, details: details, command: command, total: total}
}

func TestRequestDetailsReadPagesWithinTheContentLimits(t *testing.T) {
	p := startLargeApproval(t)
	id := p.details.RequestID
	first, data := detailsChunk(t, p.owner, map[string]any{"requestId": id})
	want := rpc.ContentChunk{DataBase64: first.DataBase64, Offset: "0", Next: "65536", Total: p.details.Total, Digest: p.details.Digest}
	if first != want || len(data) != 64<<10 {
		t.Fatalf("default read = offset %s next %s total %s with %d bytes, want offset 0 next 65536 total %s", first.Offset, first.Next, first.Total, len(data), p.details.Total)
	}
	whole := readAllDetails(t, p.owner, id, p.total)
	sum := sha256.Sum256(whole)
	if hex.EncodeToString(sum[:]) != p.details.Digest || !strings.Contains(string(whole), p.command) {
		t.Fatalf("rebuilt %d detail bytes do not match digest %s or hold the command", len(whole), p.details.Digest)
	}
	for _, params := range []map[string]any{
		{"requestId": id, "limit": 256<<10 + 1},
		{"requestId": id, "limit": -1},
		{"requestId": id, "offset": strconv.Itoa(p.total + 1)},
		{"requestId": ""},
		{"requestId": strings.Repeat("r", 129)},
	} {
		_ = p.owner.failsWith("dalgona/request/details/read", params, rpc.ErrorInvalidParams)
	}
}

func TestRequestDetailsReadIsScopedToThePendingRequestOfThisConnection(t *testing.T) {
	p := startLargeApproval(t)
	id := p.details.RequestID
	stranger := p.r.connectNative(ServeOptions{})
	legacy := p.r.connect()
	if mirrored, _ := detailsChunk(t, p.other, map[string]any{"requestId": id}); mirrored.Total == "" || mirrored.Offset != "0" {
		t.Fatalf("the other subscriber read %+v, want its own pending details", mirrored)
	}
	_ = stranger.failsWith("dalgona/request/details/read", map[string]any{"requestId": id}, rpc.ErrorNotFound)
	_ = p.owner.failsWith("dalgona/request/details/read", map[string]any{"requestId": "req-unknown"}, rpc.ErrorNotFound)
	incompatible := rpc.NativeKind(rpc.ErrorIncompatible)
	legacy.fails("dalgona/request/details/read", map[string]any{"requestId": id}, incompatible.Code, incompatible.Message)
	p.owner.send(message{ID: p.request.ID, Result: []byte(`{"decision":"decline"}`)})
	for _, c := range []*nativeClient{p.owner, p.other} {
		c.awaitEvent("serverRequest/resolved", func(event rpc.Event) bool { return fieldOf(t, event.Params, "requestId") == id })
		_ = c.failsWith("dalgona/request/details/read", map[string]any{"requestId": id}, rpc.ErrorNotFound)
	}
}
