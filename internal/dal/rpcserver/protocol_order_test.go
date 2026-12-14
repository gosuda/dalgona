package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func observedThread(t *testing.T, observer *wireClient, id string) rpc.Thread {
	t.Helper()
	var read rpc.ThreadReadResponse
	observer.ok("thread/read", map[string]any{"threadId": id, "includeTurns": true}, &read)
	if read.Thread.ID != id {
		t.Fatalf("read thread %q, want %q", read.Thread.ID, id)
	}
	return read.Thread
}

func requireProtocolError(t *testing.T, reply message, code int) {
	t.Helper()
	if reply.Error == nil || reply.Error.Code != code || reply.Error.Message == "" || len(reply.Result) != 0 {
		t.Errorf("got error %+v result %s, want error %d only", reply.Error, reply.Result, code)
	}
}

func TestRPCRejectionsPreserveNamedThreadAcrossClients(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	client, observer := r.connect(), r.connect()
	id := startThread(t, r, client, nil)
	client.ok("thread/name/set", map[string]string{"threadId": id, "name": "original"}, nil)
	turn := startTurn(t, client, id, "first")
	client.await("turn/completed", nil)
	steer := prompt(id, "must not run")
	steer["expectedTurnId"] = turn
	rename := map[string]any{"threadId": id, "name": "replacement"}
	for _, attack := range []struct {
		method string
		params map[string]any
		code   int
	}{
		{"thread/name/replace", rename, -32601},
		{"dalgona/retry/wait", map[string]any{"threadId": id, "turnId": turn, "remainingMs": 0}, -32601},
		{"thread/name/set", map[string]any{"threadId": id, "name": 23}, -32602},
		{"thread/name/set", map[string]any{"name": "replacement"}, -32602},
		{"thread/name/set", map[string]any{"threadId": "absent", "name": "replacement"}, -32602},
		{"turn/steer", steer, -32600},
	} {
		reply := client.call(attack.method, attack.params)
		requireProtocolError(t, reply, attack.code)
		thread := observedThread(t, observer, id)
		if thread.Name != "original" || thread.Status.Type != "idle" || len(thread.Turns) != 1 || thread.Turns[0].ID != turn || thread.Turns[0].Status != "completed" {
			t.Fatalf("%s %v changed named idle thread with completed turn %s: %+v", attack.method, attack.params, turn, thread)
		}
	}
}

func TestRPCRepeatedInitializeAndReusedIDsDoNotReplayWrites(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	observer, client := r.connect(), r.connect()
	id := startThread(t, r, observer, nil)
	for _, step := range []struct {
		requestID int
		name      string
	}{{91, "before"}, {7, "after"}, {7, "reused"}} {
		client.next = step.requestID - 1
		client.ok("thread/name/set", map[string]any{"threadId": id, "name": step.name, "future": map[string]string{"name": "ignored"}}, nil)
		var hello rpc.InitializeResult
		client.ok("initialize", map[string]string{"codexHome": "foreign"}, &hello)
		if hello.CodexHome != r.home {
			t.Fatalf("initialize after %s: home %q, want %q", step.name, hello.CodexHome, r.home)
		}
		thread := observedThread(t, observer, id)
		if thread.Name != step.name || len(thread.Turns) != 0 {
			t.Fatalf("request %d: want %q without turns, got %+v", step.requestID, step.name, thread)
		}
	}
}

func requireDeclinedCalls(t *testing.T, thread rpc.Thread, turn string) {
	t.Helper()
	if len(thread.Turns) != 1 || thread.Turns[0].ID != turn || thread.Turns[0].Status != "completed" {
		t.Fatalf("want one completed turn %s, got %+v", turn, thread.Turns)
	}
	for _, call := range []string{"first", "second"} {
		if item := findItem(thread.Turns[0].Items, call); item.Status != rpc.StatusDeclined {
			t.Errorf("want %s declined despite stale accept, got %+v", call, item)
		}
	}
}

func TestRPCLateApprovalCannotAcceptNextCall(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("first", "exec", `{"command":"echo first"}`)},
		llmReply{body: sseCall("second", "exec", `{"command":"echo second"}`)},
		llmReply{body: sseText("done")},
	)
	client, observer, id := openApprovalInTwoWindows(t, r)
	turn := startTurn(t, client, id, "run both")
	first := awaitServerRequest(t, client)
	client.respond(first.ID, `{"decision":"decline"}`)
	resolved := observer.await("serverRequest/resolved", nil)
	if fieldOf(t, resolved.Params, "requestId") != approvalRequestID(t, first) || fieldOf(t, resolved.Params, "resolution") != "declined" {
		t.Fatalf("want first request declined, got %s", resolved.Params)
	}
	second := awaitServerRequest(t, client)
	if approvalRequestID(t, first) == approvalRequestID(t, second) {
		t.Fatalf("approval id reused: %s", second.ID)
	}
	client.respond(first.ID, `{"decision":"accept"}`)
	client.respond(second.ID, `{"decision":"decline"}`)
	observer.await("turn/completed", nil)
	thread := observedThread(t, observer, id)
	requireDeclinedCalls(t, thread, turn)
}
