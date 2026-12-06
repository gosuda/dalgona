package acp

import (
	"encoding/json/jsontext"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSixtyFifthOpenRequestIsShed(t *testing.T) {
	f := newFixture(t)
	f.session()
	release := make(chan struct{})
	f.d.script("thread/list", func(jsontext.Value) (any, error) {
		<-release
		return rpc.ThreadListResponse{}, nil
	})
	open := make(map[string]bool, 64)
	for range 64 {
		open[string(f.ed.request("session/list", map[string]any{}))] = true
	}
	shed := f.ed.request("session/list", map[string]any{})
	if err := f.ed.failure(shed); err.Code != -32603 || err.Message != "adapter busy: too many open requests" {
		t.Fatalf("request 65 = %+v, want -32603 adapter busy: too many open requests", err)
	}
	close(release)
	for range 64 {
		m := f.ed.next()
		if m.Error != nil || !open[string(m.ID)] {
			t.Fatalf("open request answered %+v, want a result for one of the 64 open requests", m)
		}
		delete(open, string(m.ID))
	}
	var got listResult
	f.ed.result(f.ed.request("session/list", map[string]any{}), &got)
}

func TestPromptFailsWhenTheDaemonConnectionCloses(t *testing.T) {
	cases := []struct {
		name    string
		started bool
	}{
		{"while turn/start is pending", false},
		{"while the turn runs", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			sessionID := f.session()
			release := make(chan struct{})
			f.d.script("turn/start", func(jsontext.Value) (any, error) {
				<-release
				return rpc.TurnStartResponse{Turn: rpc.Turn{ID: "u1", Status: "inProgress"}}, nil
			})
			id := f.prompt(sessionID, promptText("hi"))
			f.d.await("turn/start")
			if c.started {
				close(release)
				f.d.notify("item/reasoning/textDelta", rpc.ReasoningTextDeltaNotification{ThreadID: "t1", TurnID: "u1", ItemID: "r1", Delta: "hmm"})
				f.ed.update()
			} else {
				defer close(release)
			}
			if err := f.d.conn.Close(); err != nil {
				t.Fatalf("close the daemon connection: %v", err)
			}
			if err := f.ed.failure(id); err.Code != -32603 || err.Message != "the daemon connection closed" {
				t.Fatalf("prompt error = %+v, want -32603 the daemon connection closed", err)
			}
		})
	}
}

func TestCancelBeforeTheTurnIDInterruptsOnceItIsKnown(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	release := make(chan struct{})
	f.d.script("turn/start", func(jsontext.Value) (any, error) {
		<-release
		return rpc.TurnStartResponse{Turn: rpc.Turn{ID: "u7", Status: "inProgress"}}, nil
	})
	id := f.prompt(sessionID, promptText("hi"))
	f.d.await("turn/start")
	f.ed.notify("session/cancel", map[string]any{"sessionId": sessionID})
	time.Sleep(100 * time.Millisecond)
	if n := f.d.count("turn/interrupt"); n != 0 {
		t.Fatalf("turn/interrupt calls before the turn id is known = %d, want 0", n)
	}
	close(release)
	params := paramsOf[rpc.TurnInterruptParams](t, f.d.await("turn/interrupt"))
	if params.ThreadID != "t1" || params.TurnID != "u7" {
		t.Fatalf("interrupt params = %+v, want thread t1 turn u7", params)
	}
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u7", Status: "interrupted"}})
	var result promptResult
	f.ed.result(id, &result)
	if result.StopReason != "cancelled" {
		t.Fatalf("stopReason = %q, want cancelled", result.StopReason)
	}
	if n := f.d.count("turn/interrupt"); n != 1 {
		t.Fatalf("turn/interrupt calls = %d, want 1", n)
	}
}

func TestUnknownTurnStatusFailsThePrompt(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	id := f.prompt(sessionID, promptText("hi"))
	f.d.await("turn/start")
	f.d.notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: "t1", Turn: rpc.Turn{ID: "u1", Status: "paused"}})
	if err := f.ed.failure(id); err.Code != -32603 {
		t.Fatalf("prompt error = %+v, want code -32603", err)
	}
}
