package acp

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestInitializeNegotiatesProtocol(t *testing.T) {
	f := newFixture(t)
	id := f.ed.request("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	var got initializeResult
	f.ed.result(id, &got)
	want := initializeResult{
		ProtocolVersion: 1,
		AgentCapabilities: agentCapabilities{
			LoadSession:        true,
			PromptCapabilities: promptCapabilities{Image: true},
		},
		AuthMethods: []struct{}{},
		AgentInfo:   implementation{Name: "dalgona", Title: "dalgona", Version: testVersion},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("initialize = %+v, want %+v", got, want)
	}
	call := f.d.await("initialize")
	params := paramsOf[rpc.InitializeParams](t, call)
	if params.ClientInfo.Name != "dalgona-acp" || params.ClientInfo.Version != testVersion || !params.Capabilities.RequiredHumanApproval {
		t.Fatalf("daemon initialize params = %+v", params)
	}
	if f.dials.Load() != 1 {
		t.Fatalf("dials = %d, want 1", f.dials.Load())
	}
}

func TestInitializeMissingProtocolVersion(t *testing.T) {
	f := newFixture(t)
	id := jsontext.Value("1")
	f.ed.raw(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientCapabilities":{}}}`)
	err := f.ed.failure(id)
	if err.Code != codeInvalidParams || err.Message != "missing protocolVersion" {
		t.Fatalf("error = %+v, want code %d message %q", err, codeInvalidParams, "missing protocolVersion")
	}
	if f.d.count("initialize") != 0 {
		t.Fatal("a rejected initialize must not reach the daemon")
	}
}

func TestInitializeDialFailure(t *testing.T) {
	f := newFixture(t)
	_ = f.d.conn.Close()
	id := f.ed.request("initialize", map[string]any{"protocolVersion": 1})
	err := f.ed.failure(id)
	if err.Code != codeInternal {
		t.Fatalf("code = %d, want %d", err.Code, codeInternal)
	}
}

func TestRequestBeforeInitialize(t *testing.T) {
	f := newFixture(t)
	id := f.ed.request("session/new", map[string]any{"cwd": "/work", "mcpServers": []any{}})
	err := f.ed.failure(id)
	if err.Code != codeInvalidRequest {
		t.Fatalf("code = %d, want %d", err.Code, codeInvalidRequest)
	}
	id = f.ed.request("session/prompt", map[string]any{"sessionId": "s", "prompt": []any{promptText("hi")}})
	err = f.ed.failure(id)
	if err.Code != codeInvalidRequest || err.Message != "initialize has not run" {
		t.Fatalf("prompt before initialize: %+v", err)
	}
	id = f.ed.request("session/cancel", map[string]any{"sessionId": "s"})
	err = f.ed.failure(id)
	if err.Code != codeInvalidRequest || err.Message != "initialize has not run" {
		t.Fatalf("cancel before initialize: %+v", err)
	}
	id = f.ed.request("session/set_config_option", map[string]any{"sessionId": "s", "configId": "model", "value": "m"})
	err = f.ed.failure(id)
	if err.Code != codeInvalidRequest || err.Message != "initialize has not run" {
		t.Fatalf("set_config_option before initialize: %+v", err)
	}
}

func TestMalformedLineRejected(t *testing.T) {
	f := newFixture(t)
	f.ed.raw("{not json")
	m := f.ed.next()
	if m.Method != "" || m.Error == nil || m.Error.Code != -32700 || string(m.ID) != "null" {
		t.Fatalf("reply to a non-JSON line = %+v, want code -32700 with id null", m)
	}
}

func TestSessionRequestsNeedTheirKeyParameter(t *testing.T) {
	f := newFixture(t)
	f.initialize()
	f.ed.raw(`{"jsonrpc":"2.0","id":101,"method":"session/new","params":{"mcpServers":[]}}`)
	if err := f.ed.failure(jsontext.Value("101")); err.Code != -32602 || err.Message != "missing cwd" {
		t.Fatalf("session/new without cwd: %+v, want -32602 missing cwd", err)
	}
	f.ed.raw(`{"jsonrpc":"2.0","id":102,"method":"session/load","params":{"cwd":"/work","mcpServers":[]}}`)
	if err := f.ed.failure(jsontext.Value("102")); err.Code != -32602 || err.Message != "missing sessionId" {
		t.Fatalf("session/load without sessionId: %+v, want -32602 missing sessionId", err)
	}
	if f.d.count("thread/start") != 0 || f.d.count("thread/resume") != 0 {
		t.Fatal("a request without its key parameter reached the daemon")
	}
}

func TestNotificationGetsNoReply(t *testing.T) {
	f := newFixture(t)
	f.ed.raw(`{"jsonrpc":"2.0","method":"session/unknown","params":{}}`)
	f.ed.raw(`{"jsonrpc":"2.0","method":"session/new","params":{"cwd":"/work","mcpServers":[]}}`)
	id := f.ed.request("session/mode", map[string]any{"sessionId": "s"})
	if err := f.ed.failure(id); err.Code != -32601 {
		t.Fatalf("unknown method request: %+v, want -32601", err)
	}
	_ = f.ed.in.Close()
	if err := f.finish(); err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	for line := range f.ed.lines {
		t.Fatalf("the adapter answered a notification: %s", line)
	}
}

func TestLineLimitIsSixteenMebibytes(t *testing.T) {
	const limit = 16 << 20
	prefix, suffix := `{"jsonrpc":"2.0","id":1,"method":"x/pad","params":{"pad":"`, `"}}`
	fill := limit - 1 - len(prefix) - len(suffix)
	f := newFixture(t)
	go func() { _, _ = io.WriteString(f.ed.in, prefix+strings.Repeat("a", fill)+suffix+"\n") }()
	if err := f.ed.failure(jsontext.Value("1")); err.Code != -32601 {
		t.Fatalf("a %d byte line: %+v, want -32601 for its unknown method", limit-1, err)
	}
	over := prefix + strings.Repeat("a", fill+1) + suffix + "\n"
	dial := func(context.Context) (io.ReadWriteCloser, error) { return nil, errors.New("no daemon") }
	if err := Serve(t.Context(), strings.NewReader(over), io.Discard, Options{Dial: dial}); !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("Serve with a %d byte line returned %v, want bufio.ErrTooLong", limit, err)
	}
}

func TestNonRequestRejected(t *testing.T) {
	f := newFixture(t)
	f.ed.raw("null")
	f.ed.raw("{}")
	m := f.ed.next()
	if m.Method != "" || m.Error == nil {
		t.Fatalf("expected an error response, got %+v", m)
	}
	if m.Error.Code != codeInvalidRequest || string(m.ID) != "null" {
		t.Fatalf("reply to null = %+v, want code %d with id null", m, codeInvalidRequest)
	}
	m = f.ed.next()
	if m.Method != "" || m.Error == nil {
		t.Fatalf("expected an error response, got %+v", m)
	}
	if m.Error.Code != codeInvalidRequest || string(m.ID) != "null" {
		t.Fatalf("reply to {} = %+v, want code %d with id null", m, codeInvalidRequest)
	}
}

func TestNewSessionStartsThread(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	call := f.d.await("thread/start")
	if params := paramsOf[rpc.ThreadStartParams](t, call); params.Cwd != "/work" {
		t.Fatalf("thread cwd = %q, want /work", params.Cwd)
	}
	if sessionID != "t1" {
		t.Fatalf("sessionId = %q, want t1", sessionID)
	}
}

func TestNewSessionMCPServersNotice(t *testing.T) {
	f := newFixture(t)
	f.initialize()
	servers := []any{map[string]any{"type": "stdio", "name": "x", "command": "true", "args": []any{}, "env": []any{}}}
	id := f.ed.request("session/new", map[string]any{"cwd": "/work", "mcpServers": servers})
	var got sessionResult
	f.ed.result(id, &got)
	if got.SessionID == "" {
		t.Fatal("session/new returned no session id")
	}
	u := f.ed.update()
	if u.SessionID != got.SessionID || u.Update["sessionUpdate"] != kindAgentChunk {
		t.Fatalf("update = %+v", u)
	}
	content, _ := u.Update["content"].(map[string]any)
	if content["text"] != mcpNotice {
		t.Fatalf("notice text = %v, want %q", content["text"], mcpNotice)
	}
}

func TestPromptStreamsAndCompletes(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, promptText("hello"))
	call := f.d.await("turn/start")
	params := paramsOf[rpc.TurnStartParams](t, call)
	if len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != "hello" {
		t.Fatalf("turn input = %+v", params.Input)
	}
	f.d.notify("item/agentMessage/delta", rpc.AgentMessageDeltaNotification{ThreadID: "t1", TurnID: "u1", ItemID: "m1", Delta: "he"})
	u := f.ed.update()
	if u.SessionID != sessionID || u.Update["sessionUpdate"] != kindAgentChunk {
		t.Fatalf("delta update = %+v", u)
	}
	f.d.notify("item/completed", rpc.ItemCompletedNotification{ThreadID: "t1", TurnID: "u1", Item: rpc.Item{Type: itemAgent, ID: "m1", Text: "hello world", Status: "completed"}})
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(id, &result)
	if result.StopReason != stopEndTurn {
		t.Fatalf("stopReason = %q, want %q", result.StopReason, stopEndTurn)
	}
}

func TestPromptUnstreamedItemEmitted(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, promptText("hi"))
	f.d.await("turn/start")
	f.d.notify("item/completed", rpc.ItemCompletedNotification{ThreadID: "t1", TurnID: "u1", Item: rpc.Item{Type: itemAgent, ID: "m1", Text: "whole reply", Status: "completed"}})
	u := f.ed.update()
	content, _ := u.Update["content"].(map[string]any)
	if content["text"] != "whole reply" {
		t.Fatalf("unstreamed item text = %v", content["text"])
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(id, &result)
}

func TestPromptImageBlock(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, map[string]any{"type": "image", "data": "QUJD", "mimeType": "image/png"})
	call := f.d.await("turn/start")
	params := paramsOf[rpc.TurnStartParams](t, call)
	if len(params.Input) != 1 || params.Input[0].Type != "image" || params.Input[0].URL != "data:image/png;base64,QUJD" {
		t.Fatalf("turn input = %+v", params.Input)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(id, &result)
	if result.StopReason != stopEndTurn {
		t.Fatalf("stopReason = %q", result.StopReason)
	}
}

func TestPromptUnknownSession(t *testing.T) {
	f := newFixture(t)
	f.session()
	id := f.prompt("nope", promptText("hi"))
	err := f.ed.failure(id)
	if err.Code != codeInvalidParams {
		t.Fatalf("code = %d, want %d", err.Code, codeInvalidParams)
	}
}

func TestPromptUnsupportedBlock(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, map[string]any{"type": "audio", "data": "QUJD", "mimeType": "audio/wav"})
	err := f.ed.failure(id)
	if err.Code != codeInvalidParams {
		t.Fatalf("code = %d, want %d", err.Code, codeInvalidParams)
	}
	if f.d.count("turn/start") != 0 {
		t.Fatal("an unsupported block must not reach the daemon")
	}
}

func TestPromptFailedTurn(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, promptText("boom"))
	f.d.await("turn/start")
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "failed", Error: &rpc.TurnError{Message: "model exploded"}}})
	err := f.ed.failure(id)
	if err.Code != codeInternal || err.Message != "model exploded" {
		t.Fatalf("error = %+v", err)
	}
}

func TestConcurrentPromptRejected(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	first := f.prompt(sessionID, promptText("one"))
	f.d.await("turn/start")
	second := f.prompt(sessionID, promptText("two"))
	err := f.ed.failure(second)
	if err.Code != codeInvalidRequest {
		t.Fatalf("code = %d, want %d", err.Code, codeInvalidRequest)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(first, &result)
}

func TestCancelInterruptsActiveTurn(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	promptID := f.prompt(sessionID, promptText("hi"))
	f.d.await("turn/start")
	f.ed.notify("session/cancel", map[string]any{"sessionId": sessionID})
	interrupt := f.d.await("turn/interrupt")
	params := paramsOf[rpc.TurnInterruptParams](t, interrupt)
	if params.ThreadID != "t1" || params.TurnID != "u1" {
		t.Fatalf("interrupt params = %+v", params)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "interrupted"}})
	var result promptResult
	f.ed.result(promptID, &result)
	if result.StopReason != stopCancelled {
		t.Fatalf("stopReason = %q, want %q", result.StopReason, stopCancelled)
	}
}

func TestCancelUnknownSessionIsNoop(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.ed.notify("session/cancel", map[string]any{"sessionId": "ghost"})
	time.Sleep(100 * time.Millisecond)
	if n := f.d.count("turn/interrupt"); n != 0 {
		t.Fatalf("turn/interrupt calls = %d, want 0", n)
	}
}

func TestSetConfigOptionRefusals(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.ed.request("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": "model", "type": "id", "value": "x"})
	err := f.ed.failure(id)
	if err.Code != codeMethodNotFound || err.Message != modelRefusal {
		t.Fatalf("error = %+v, want code %d message %q", err, codeMethodNotFound, modelRefusal)
	}
	id = f.ed.request("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": "theme", "type": "id", "value": "x"})
	err = f.ed.failure(id)
	if err.Code != codeMethodNotFound {
		t.Fatalf("code = %d, want %d", err.Code, codeMethodNotFound)
	}
}

func TestSessionListFiltersByCwd(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.d.script("thread/list", func(jsontext.Value) (any, error) {
		return rpc.ThreadListResponse{Data: []rpc.Thread{
			{ID: "a", Cwd: "/work", Name: "alpha", UpdatedAt: 1700000000},
			{ID: "b", Cwd: "/other", Preview: "beta"},
		}}, nil
	})
	id := f.ed.request("session/list", map[string]any{"cwd": "/work", "cursor": nil})
	var got listResult
	f.ed.result(id, &got)
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "a" {
		t.Fatalf("sessions = %+v", got.Sessions)
	}
	info := got.Sessions[0]
	if info.Title != "alpha" || info.UpdatedAt != "2023-11-14T22:13:20Z" {
		t.Fatalf("session info = %+v", info)
	}
}

func TestSessionListEmptyCwdKeepsAll(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.d.script("thread/list", func(jsontext.Value) (any, error) {
		return rpc.ThreadListResponse{Data: []rpc.Thread{
			{ID: "a", Cwd: "/work"},
			{ID: "b", Cwd: "/other"},
		}}, nil
	})
	id := f.ed.request("session/list", map[string]any{"cwd": "", "cursor": ""})
	var got listResult
	f.ed.result(id, &got)
	if len(got.Sessions) != 2 {
		t.Fatalf("sessions = %+v", got.Sessions)
	}
}

func makeCwdThreads(n int, cwd string) []rpc.Thread {
	out := make([]rpc.Thread, n)
	for i := range out {
		out[i] = rpc.Thread{ID: "w" + strconv.Itoa(i), Cwd: cwd}
	}
	return out
}

func TestSessionListCwdDeduplicatesOverlappingPages(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.d.script("thread/list", func(raw jsontext.Value) (any, error) {
		var p rpc.ThreadListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Cursor == "" {
			return rpc.ThreadListResponse{Data: []rpc.Thread{
				{ID: "b", Cwd: "/other"},
				{ID: "a", Cwd: "/work", Name: "first"},
			}, NextCursor: "2"}, nil
		}
		return rpc.ThreadListResponse{Data: []rpc.Thread{
			{ID: "a", Cwd: "/work", Name: "later"},
			{ID: "b", Cwd: "/work", Name: "second"},
		}}, nil
	})
	id := f.ed.request("session/list", map[string]any{"cwd": "/work"})
	var got listResult
	f.ed.result(id, &got)
	want := []sessionInfo{
		{SessionID: "a", Cwd: "/work", Title: "first"},
		{SessionID: "b", Cwd: "/work", Title: "second"},
	}
	if !reflect.DeepEqual(got.Sessions, want) {
		t.Fatalf("overlapping pages = %+v, want first match per ID %+v", got.Sessions, want)
	}
}

func TestSessionListCwdAdvancesAcrossPages(t *testing.T) {
	f := newFixture(t)
	f.session()
	var cursors []string
	f.d.script("thread/list", func(raw jsontext.Value) (any, error) {
		var p rpc.ThreadListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		cursors = append(cursors, p.Cursor)
		switch p.Cursor {
		case "":
			return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "o1", Cwd: "/other"}}, NextCursor: "50"}, nil
		case "50":
			return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "w1", Cwd: "/work", Name: "found"}, {ID: "o2", Cwd: "/other"}}, NextCursor: "100"}, nil
		default:
			return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "o3", Cwd: "/other"}}}, nil
		}
	})
	id := f.ed.request("session/list", map[string]any{"cwd": "/work", "cursor": nil})
	var got listResult
	f.ed.result(id, &got)
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "w1" || got.NextCursor != "" {
		t.Fatalf("result = %+v, want only w1 with empty nextCursor", got)
	}
	if !reflect.DeepEqual(cursors, []string{"", "50", "100"}) {
		t.Fatalf("cursors = %v, want [\"\" 50 100]", cursors)
	}
}

func TestSessionListCwdStopsOncePageFilled(t *testing.T) {
	f := newFixture(t)
	f.session()
	firstPage := makeCwdThreads(sessionListPageSize, "/work")
	calls := 0
	f.d.script("thread/list", func(raw jsontext.Value) (any, error) {
		calls++
		var p rpc.ThreadListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Cursor == "" {
			return rpc.ThreadListResponse{Data: firstPage, NextCursor: "50"}, nil
		}
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "tail", Cwd: "/work"}}}, nil
	})
	var page1 listResult
	f.ed.result(f.ed.request("session/list", map[string]any{"cwd": "/work", "cursor": nil}), &page1)
	if len(page1.Sessions) != sessionListPageSize || page1.NextCursor != "50" || calls != 1 {
		t.Fatalf("page1 = len %d cursor %q calls %d", len(page1.Sessions), page1.NextCursor, calls)
	}
	var page2 listResult
	f.ed.result(f.ed.request("session/list", map[string]any{"cwd": "/work", "cursor": "50"}), &page2)
	want := listResult{Sessions: []sessionInfo{{SessionID: "tail", Cwd: "/work"}}}
	if !reflect.DeepEqual(page2, want) {
		t.Fatalf("page2 = %+v, want %+v", page2, want)
	}
}

func TestSessionListCwdStopsOnCyclicCursor(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.d.script("thread/list", func(raw jsontext.Value) (any, error) {
		var p rpc.ThreadListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		next := "50"
		if p.Cursor == "50" {
			next = "100"
		}
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "o", Cwd: "/other"}}, NextCursor: next}, nil
	})
	var got listResult
	f.ed.result(f.ed.request("session/list", map[string]any{"cwd": "/work", "cursor": nil}), &got)
	if len(got.Sessions) != 0 || got.NextCursor != "" {
		t.Fatalf("result = %+v, want empty sessions and no cursor", got)
	}
}

func TestLoadSessionResumesAndReplays(t *testing.T) {
	f := newFixture(t)
	f.session()
	f.d.script("thread/resume", func(jsontext.Value) (any, error) {
		return rpc.ThreadResumeResponse{Thread: rpc.Thread{ID: "t9"}}, nil
	})
	f.d.script("thread/turns/list", func(jsontext.Value) (any, error) {
		return rpc.ThreadTurnsListResponse{Data: []rpc.Turn{{
			ID: "u0",
			Items: []rpc.Item{
				{Type: itemUser, ID: "i1", Text: "earlier question"},
				{Type: itemAgent, ID: "i2", Text: "earlier answer"},
				{Type: itemCommand, ID: "i3", Text: "ignored tool"},
			},
		}}}, nil
	})
	id := f.ed.request("session/load", map[string]any{"sessionId": "t9", "cwd": "/work", "mcpServers": []any{}})
	resume := f.d.await("thread/resume")
	if params := paramsOf[rpc.ThreadResumeParams](t, resume); params.ThreadID != "t9" || !params.ExcludeTurns {
		t.Fatalf("resume params = %+v", params)
	}
	first := f.ed.update()
	if first.SessionID != "t9" || !reflect.DeepEqual(first.Update, map[string]any{
		"sessionUpdate": kindUserChunk,
		"content":       map[string]any{"type": "text", "text": "earlier question"},
	}) {
		t.Fatalf("first replay update = %+v", first)
	}
	second := f.ed.update()
	if second.SessionID != "t9" || !reflect.DeepEqual(second.Update, map[string]any{
		"sessionUpdate": kindAgentChunk,
		"content":       map[string]any{"type": "text", "text": "earlier answer"},
	}) {
		t.Fatalf("second replay update = %+v", second)
	}
	f.ed.result(id, &map[string]any{})
	if f.d.count("thread/turns/list") != 1 {
		t.Fatal("a single replay page must not loop")
	}
}

func TestToolCallNotifications(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	promptID := f.prompt(sessionID, promptText("run it"))
	f.d.await("turn/start")
	f.d.notify("item/started", rpc.ItemStartedNotification{ThreadID: "t1", TurnID: "u1", Item: rpc.Item{Type: itemCommand, ID: "c1", Command: "ls -la", Status: "inProgress"}})
	u := f.ed.update()
	if u.Update["sessionUpdate"] != "tool_call" {
		t.Fatalf("started update = %+v", u.Update)
	}
	if u.Update["kind"] != "execute" || u.Update["status"] != "in_progress" || u.Update["title"] != "ls -la" {
		t.Fatalf("tool call = %+v", u.Update)
	}
	f.d.notify("item/completed", rpc.ItemCompletedNotification{ThreadID: "t1", TurnID: "u1", Item: rpc.Item{Type: itemCommand, ID: "c1", Command: "ls -la", Status: "completed", Output: "done"}})
	u = f.ed.update()
	if u.Update["sessionUpdate"] != "tool_call_update" || u.Update["status"] != "completed" {
		t.Fatalf("completed update = %+v", u.Update)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(promptID, &result)
}

func TestReasoningDeltaStreamsThought(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	promptID := f.prompt(sessionID, promptText("think"))
	f.d.await("turn/start")
	f.d.notify("item/reasoning/textDelta", rpc.ReasoningTextDeltaNotification{ThreadID: "t1", TurnID: "u1", ItemID: "r1", Delta: "hmm"})
	u := f.ed.update()
	if u.Update["sessionUpdate"] != kindThoughtChunk {
		t.Fatalf("thought update = %+v", u.Update)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(promptID, &result)
}

func TestTurnPlanAndUsage(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	promptID := f.prompt(sessionID, promptText("plan"))
	f.d.await("turn/start")
	f.d.notify("turn/plan/updated", rpc.TurnPlanUpdatedNotification{ThreadID: "t1", TurnID: "u1", Plan: []rpc.TurnPlanStep{{Step: "first", Status: "inProgress"}, {Step: "second", Status: "pending"}}})
	assertPlanUpdate(t, f.ed.update())
	cost := int64(1500000)
	f.d.notify("thread/tokenUsage/updated", rpc.ThreadTokenUsageUpdatedNotification{ThreadID: "t1", TurnID: "u1", TokenUsage: rpc.ThreadTokenUsage{
		Last:               rpc.TokenUsageBreakdown{TotalTokens: 42},
		ModelContextWindow: 1000,
		CostUsdMicros:      &cost,
	}})
	assertUsageUpdate(t, f.ed.update())
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(promptID, &result)
}

func assertPlanUpdate(t *testing.T, u updateNote) {
	t.Helper()
	if u.Update["sessionUpdate"] != "plan" {
		t.Fatalf("plan update = %+v", u.Update)
	}
	entries, _ := u.Update["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("plan entries = %+v", u.Update)
	}
	first, _ := entries[0].(map[string]any)
	if first["status"] != "in_progress" || first["priority"] != "medium" {
		t.Fatalf("plan entry = %+v", first)
	}
}

func assertUsageUpdate(t *testing.T, u updateNote) {
	t.Helper()
	if u.Update["sessionUpdate"] != "usage_update" || u.Update["used"] != float64(42) || u.Update["size"] != float64(1000) {
		t.Fatalf("usage update = %+v", u.Update)
	}
	c, _ := u.Update["cost"].(map[string]any)
	if c["amount"] != 1.5 || c["currency"] != "USD" {
		t.Fatalf("cost = %+v", c)
	}
}

func TestRequestPermissionRoundTrip(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	promptID := f.prompt(sessionID, promptText("approve me"))
	f.d.await("turn/start")
	var approval struct {
		Decision string `json:"decision"`
	}
	answered := make(chan error, 1)
	go func() {
		answered <- f.d.conn.Call(t.Context(), "item/commandExecution/requestApproval",
			jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"c1","command":"rm -rf /","reason":"cleanup"}`), &approval)
	}()
	perm := f.ed.next()
	if perm.Method != "session/request_permission" || len(perm.ID) == 0 {
		t.Fatalf("expected a permission request, got %+v", perm)
	}
	assertPermissionRequest(t, perm.Params, sessionID)
	f.ed.respond(perm.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow_once"}})
	if err := <-answered; err != nil {
		t.Fatalf("daemon request: %v", err)
	}
	if approval.Decision != "accept" {
		t.Fatalf("approval decision = %q, want accept", approval.Decision)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "completed"}})
	var result promptResult
	f.ed.result(promptID, &result)
}

func assertPermissionRequest(t *testing.T, params jsontext.Value, sessionID string) {
	t.Helper()
	var req struct {
		SessionID string       `json:"sessionId"`
		ToolCall  toolCallNote `json:"toolCall"`
		Options   []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		t.Fatal(err)
	}
	if req.SessionID != sessionID || req.ToolCall.Kind != "execute" || req.ToolCall.Title != "rm -rf /" {
		t.Fatalf("permission request = %+v", req)
	}
	if len(req.Options) != 2 {
		t.Fatalf("options = %+v", req.Options)
	}
}

func TestServeNeedsDialer(t *testing.T) {
	err := Serve(t.Context(), nil, io.Discard, Options{})
	if err == nil {
		t.Fatal("Serve without a dialer must fail")
	}
}
