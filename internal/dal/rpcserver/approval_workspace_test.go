package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func requestWorkspaceTrust(t *testing.T, thread *agent.Thread) <-chan agent.Reply {
	t.Helper()
	replies := make(chan agent.Reply, 1)
	go func() {
		reply, err := thread.RequestWorkspaceApproval(t.Context(), agent.WorkspaceApprovalRequest{
			Cwd: "/work/repo",
			Servers: []agent.WorkspaceServer{
				{Name: "zeta", URL: "https://mcp.example/z"},
				{Name: "alpha", Command: "/opt/srv", Args: []string{"--fast"}, Env: []string{"TOKEN=secret"}},
			},
		})
		if err != nil {
			t.Errorf("RequestWorkspaceApproval: %v", err)
		}
		replies <- reply
	}()
	return replies
}

func checkWorkspaceTrustParams(t *testing.T, raw jsontext.Value, threadID string) {
	t.Helper()
	var got struct {
		ThreadID string  `json:"threadId"`
		ItemID   *string `json:"itemId"`
		Cwd      string  `json:"cwd"`
		Command  string  `json:"command"`
		Reason   string  `json:"reason"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	want := [...]string{
		threadID,
		"/work/repo",
		"/opt/srv --fast env TOKEN=<redacted>\nhttps://mcp.example/z",
		"Trust MCP servers for workspace /work/repo?\nalpha: /opt/srv --fast env TOKEN=<redacted>\nzeta: https://mcp.example/z",
	}
	if fields := [...]string{got.ThreadID, got.Cwd, got.Command, got.Reason}; fields != want {
		t.Fatalf("workspace trust thread, cwd, command and reason = %q, want %q", fields, want)
	}
	if got.ItemID == nil || *got.ItemID != "" {
		t.Fatalf("workspace trust itemId in %s, want a present empty string", raw)
	}
}

func TestWorkspaceTrustPromptReusesCommandApprovalOnTheWire(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	thread, err := r.host.Resume(t.Context(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	replies := requestWorkspaceTrust(t, thread)
	request := awaitApprovalRequest(t, c)
	if request.Method != "item/commandExecution/requestApproval" {
		t.Fatalf("workspace trust method = %s, want item/commandExecution/requestApproval", request.Method)
	}
	checkWorkspaceTrustParams(t, request.Params, threadID)
	c.respond(request.ID, `{"decision":"accept"}`)
	select {
	case reply := <-replies:
		if reply != agent.ReplyAccept {
			t.Fatalf("workspace trust reply = %v, want accept", reply)
		}
	case <-time.After(waitLimit):
		t.Fatal("the workspace trust request did not return")
	}
}
