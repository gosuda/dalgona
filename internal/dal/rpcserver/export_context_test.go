package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"path/filepath"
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

func TestThreadExportContextLeavesInterruptedTurnUnloaded(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	r.llm.push(llmReply{body: sseText("future answer")})
	id := startThread(t, r, c, nil)
	startTurn(t, c, id, "unfinished question")
	c.await("turn/completed", nil)
	raw := stoppedJournal(t, r, id)
	before, _, ok := strings.Cut(raw, "future answer")
	if !ok {
		t.Fatal("journal missing future answer")
	}
	prefix := before[:strings.LastIndexByte(before, '\n')+1]
	client, restarted := (journalAttack{input: prefix}).restart(t, r, id)
	requests := modelRequests(restarted)
	status, statusErr := restarted.cfg.Journal.Status(id)
	if statusErr != nil {
		t.Fatal(statusErr)
	}
	var result rpc.ThreadExportResult
	client.ok(rpc.MethodThreadExport, rpc.ThreadExportParams{ThreadID: id, Format: "context"}, &result)
	var body struct {
		Head     uint64 `json:"head"`
		Messages []struct {
			Text string `json:"text"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(result.Content), &body); err != nil {
		t.Fatal(err)
	}
	if body.Head != status.HeadSeq {
		t.Fatalf("head %d want %d", body.Head, status.HeadSeq)
	}
	if len(body.Messages) != 1 {
		t.Fatalf("messages %d want 1", len(body.Messages))
	}
	if text := body.Messages[0].Text; text != "unfinished question" {
		t.Fatalf("message text %q want %q", text, "unfinished question")
	}
	if got := readFileText(t, filepath.Join(restarted.home, "sessions", id, "journal.jsonl")); got != prefix {
		t.Fatalf("journal changed on export: %d bytes want %d", len(got), len(prefix))
	}
	if got := modelRequests(restarted); got != requests {
		t.Fatalf("model requests %v want %v", got, requests)
	}
}
