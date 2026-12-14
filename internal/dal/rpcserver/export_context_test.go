package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestThreadExportContextFormat(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	r.llm.push(llmReply{body: sseText("held response")})
	id := startThread(t, r, c, nil)
	startTurn(t, c, id, "held question")
	c.await("turn/completed", nil)
	thread, err := r.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	var result rpc.ThreadExportResult
	c.ok(rpc.MethodThreadExport, rpc.ThreadExportParams{ThreadID: id, Format: "context"}, &result)
	var body struct {
		Head     uint64           `json:"head"`
		System   string           `json:"system"`
		Messages []jsontext.Value `json:"messages"`
	}
	if err := json.Unmarshal([]byte(result.Content), &body); err != nil {
		t.Fatal(err)
	}
	if body.Head != status.Head || body.System == "" || len(body.Messages) != 2 || !strings.HasSuffix(result.Filename, ".context.json") {
		t.Fatalf("head %d want %d, system bytes %d, messages %d, filename %q", body.Head, status.Head, len(body.System), len(body.Messages), result.Filename)
	}
	c.fails(rpc.MethodThreadExport, rpc.ThreadExportParams{ThreadID: id, Format: "request"}, rpc.CodeInvalidParams, "format must be markdown, json or context")
}
