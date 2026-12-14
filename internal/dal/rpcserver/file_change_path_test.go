package rpcserver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	editRoot      = "fixture-mask-value"
	shownEditPath = "{{secret:EDIT_PROBE_TOKEN}}/a.txt"
)

func TestStoredChangeHidesSecretRoot(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", editRoot)
	r := newRig(t, config.ApprovalYolo)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.cfg.Journal.PutBlob([]byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	files := []event.FileChange{
		{Path: editRoot + "/a.txt", PostSHA: sha, PostBlob: &event.BlobRef{Blob: sha, Bytes: 4}},
		{Path: editRoot + "/b.txt", PostSHA: sha},
	}
	err = thread.Append(t.Context(), event.TurnStarted{TurnID: "u"}, event.ToolStarted{TurnID: "u", CallID: "p", Tool: "patch", Class: "edit", Args: []byte(`{}`), Files: files})
	if err != nil {
		t.Fatal(err)
	}
	c := r.connect()
	check := func(status string) {
		t.Helper()
		var response rpc.ThreadReadResponse
		c.ok("thread/read", map[string]any{"threadId": thread.ID(), "includeTurns": true}, &response)
		item := findItem(response.Thread.Turns[0].Items, "p")
		expect(t, item.Status == status, "replayed change status", item)
		expect(t, len(item.Changes) == 2, "replayed changes", item)
		change := item.Changes[0]
		if change.Path != shownEditPath || !strings.Contains(change.Diff, "--- a/"+shownEditPath+"\n+++ b/"+shownEditPath+"\n") || item.Changes[1].Path != "{{secret:EDIT_PROBE_TOKEN}}/b.txt" {
			t.Errorf("%s replay exposes file paths: %+v", status, item.Changes)
		}
	}
	check("inProgress")
	err = thread.Append(t.Context(), event.ToolCompleted{CallID: "p", OK: true, Recovered: "none"}, event.TurnCompleted{TurnID: "u", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	check("completed")
}

func TestMaskedFlowPathDoesNotResolveSecretFile(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", editRoot)
	r := newRig(t, config.ApprovalYolo)
	if err := os.Mkdir(filepath.Join(r.cwd, editRoot), 0o700); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, r, editRoot+"/a.go", "package sample\nfunc Hidden() {}\n")
	c := r.connect()
	id := startThread(t, r, c, nil)
	var flow rpc.FlowQueryResult
	c.ok(rpc.MethodFlowQuery, map[string]any{"threadId": id, "path": "{{secret:EDIT_PROBE_TOKEN}}/a.go"}, &flow)
	if len(flow.Symbols)+len(flow.Updated)+len(flow.Untouched) != 0 {
		t.Fatalf("masked path resolved a file: %+v", flow)
	}
}

func TestLiveChangeHidesSecretRootAndRestoresFile(t *testing.T) {
	for _, decision := range []string{"accept", "decline"} {
		t.Run(decision, func(t *testing.T) {
			t.Setenv("EDIT_PROBE_TOKEN", editRoot)
			r := newRig(t, config.ApprovalAsk)
			editStyleTools(t, r)
			if err := os.Mkdir(filepath.Join(r.cwd, editRoot), 0o700); err != nil {
				t.Fatal(err)
			}
			const path = editRoot + "/a.txt"
			writeWorkspaceFile(t, r, path, "one\n")
			r.llm.push(llmReply{body: sseCall("p", "patch", `{"changes":[{"path":"`+path+`","old":"one","new":"uno"}]}`)}, llmReply{body: sseText("done")})
			c := r.connect()
			id := startThread(t, r, c, nil)
			startTurn(t, c, id, "edit")
			request := awaitApprovalRequest(t, c)
			c.respond(request.ID, `{"decision":"`+decision+`"}`)
			notes := c.collect()
			item := findItem(readTurn(t, notes).completed, "p")
			var read rpc.ThreadReadResponse
			c.ok("thread/read", map[string]any{"threadId": id, "includeTurns": true}, &read)
			if decision == "accept" {
				requireMaskedUndo(t, r, c, id, item)
			} else {
				requireDeclinedReplay(t, item, findItem(read.Thread.Turns[0].Items, "p"))
			}
			if readWorkspace(t, r, path) != "one\n" {
				t.Fatal("original file not restored")
			}
			requireMaskedEditWire(t, c)
		})
	}
}

func requireMaskedUndo(t *testing.T, r *rig, c *wireClient, id string, item rpc.Item) {
	t.Helper()
	const path = editRoot + "/a.txt"
	if item.Status != "completed" || len(item.Changes) != 1 || readWorkspace(t, r, path) != "uno\n" {
		t.Fatalf("edit did not apply: %+v", item)
	}
	var restored rpc.UndoFilesResult
	c.ok("dalgona/thread/undoFiles", map[string]any{"threadId": id}, &restored)
	if len(restored.Files) != 1 || restored.Files[0].Path != shownEditPath {
		t.Errorf("unsafe undo reply: %+v", restored)
	}
	refused := c.call("dalgona/thread/undoFiles", map[string]any{"threadId": id, "dryRun": true})
	if refused.Error == nil || refused.Error.Code != rpc.CodeInvalidRequest || strings.Contains(refused.Error.Message, editRoot) {
		t.Errorf("unsafe drift refusal: %v", refused.Error)
	}
}

func requireDeclinedReplay(t *testing.T, live, stored rpc.Item) {
	t.Helper()
	if !reflect.DeepEqual(live, stored) || stored.Status != "declined" || len(stored.Changes) != 0 || !strings.Contains(string(stored.Arguments), shownEditPath) || stored.Output != "declined by user" {
		t.Errorf("declined live/replay mismatch: %+v vs %+v", live, stored)
	}
}

func requireMaskedEditWire(t *testing.T, c *wireClient) {
	t.Helper()
	if changes := patchChanges(t, c); len(changes) != 1 || changes[0].Path != shownEditPath {
		t.Errorf("want one masked patch change, got %+v", changes)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.arrivals {
		if strings.Contains(string(m.Params), editRoot) || strings.Contains(string(m.Result), editRoot) {
			t.Errorf("%s exposed secret root: %s %s", m.Method, m.Params, m.Result)
		}
	}
}
