package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func startReply(t *testing.T, start tea.Cmd) resultMsg {
	t.Helper()
	for _, msg := range commandMsgs(start) {
		if reply, ok := msg.(resultMsg); ok && reply.op == "send" {
			return reply
		}
	}
	t.Fatal("missing turn/start reply")
	return resultMsg{}
}

func interruptBeforeStartReply(t *testing.T, caller *fakeCaller) (model, tea.Msg) {
	t.Helper()
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.input.composer.SetValue("work")
	m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("Enter sent no prompt")
	}
	reply := startReply(t, start)
	m = firstEscArms(t, m, caller)
	m, cmd := drive(t, m, press(tea.KeyEscape, 0, ""))
	if cmd != nil {
		m = runCommand(t, m, cmd, "second Esc")
	}
	if len(caller.calls) != 1 || caller.calls[0].method != "turn/start" {
		t.Errorf("calls before start reply = %+v, want only turn/start", caller.calls)
	}
	if m.notice != wantInterruptNotice || m.noticeError || m.thread.state != stateRunning {
		t.Errorf("early interrupt notice %q, state %q", m.notice, m.thread.state)
	}
	return m, reply
}

func TestEarlyInterruptWaitsForTurnID(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	m, cmd := drive(t, m, reply)
	m = runCommand(t, m, cmd, "start reply did not dispatch the deferred interrupt")
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if len(caller.calls) != 2 || caller.calls[1].method != "turn/interrupt" || caller.calls[1].params != want {
		t.Fatalf("calls = %+v, want one interrupt for %+v", caller.calls, want)
	}
	if m.noticeError || m.notice != wantInterruptNotice || m.thread.state != stateInterrupted {
		t.Fatalf("interrupt reply notice %q, state %q", m.notice, m.thread.state)
	}
}

func TestPreviousIdleDoesNotDropDeferredInterrupt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
	m, cmd := drive(t, m, reply)
	runCommand(t, m, cmd, "previous idle dropped the deferred interrupt")
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if len(caller.calls) != 2 || caller.calls[1].method != "turn/interrupt" || caller.calls[1].params != want {
		t.Fatalf("calls after idle = %+v, want one interrupt for %+v", caller.calls, want)
	}
}

func TestUnidentifiedReplyCannotRedirectAnInterrupt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, _ := interruptBeforeStartReply(t, caller)
	m = deliverEvent(t, m, resultMsg{op: "send", value: new(rpc.TurnStartResponse)})
	assertContains(t, m.View().WindowTitle, "Unknown")
	assertContains(t, m.notice, "interrupt was not sent", "/resume")
	m = deliverEvent(t, typeText(t, m, "new work"), press(tea.KeyEnter, 0, ""))
	assertContains(t, m.View().WindowTitle, "Working")
	if len(caller.calls) != 2 || caller.calls[0].method != "turn/start" || caller.calls[1].method != "turn/start" {
		t.Fatalf("an unconfirmed interrupt was applied to a later turn: %+v", caller.calls)
	}
}

func TestTurnStartedDoesNotEraseDispatchedInterruptNotice(t *testing.T) {
	t.Parallel()
	m, reply := interruptBeforeStartReply(t, new(fakeCaller))
	m, cmd := drive(t, m, reply)
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	if m.notice != wantInterruptNotice {
		t.Fatalf("turn/started erased outstanding interrupt notice: %q", m.notice)
	}
	runCommand(t, m, cmd, "missing interrupt after start reply")
}

func TestFailedStartDoesNotInterruptRetry(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, _ := interruptBeforeStartReply(t, caller)
	m, _ = drive(t, m, resultMsg{op: "send", text: "work", err: errors.New("rejected")})
	if !m.noticeError || m.thread.state != stateFailed {
		t.Fatalf("start error notice %q, state %q", m.notice, m.thread.state)
	}
	m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("retry sent no prompt")
	}
	m, cmd := drive(t, m, startReply(t, start))
	if cmd != nil {
		m = runCommand(t, m, cmd, "retry reply")
	}
	if len(caller.calls) != 2 || caller.calls[1].method != "turn/start" || m.thread.state != stateRunning {
		t.Fatalf("retry inherited interrupt: calls %+v, state %q", caller.calls, m.thread.state)
	}
}
