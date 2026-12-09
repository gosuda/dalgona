package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func escOnCard(t *testing.T, m model, caller *fakeCaller, request string) (model, rpc.TurnInterruptParams) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", params: []byte(request), answer: answer})
	m = armModel(m)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	select {
	case got := <-answer:
		want := rpc.CommandExecutionRequestApprovalResponse{Decision: "cancel"}
		if got.err != nil || got.value != want {
			t.Fatalf("Esc answered %#v, want the cancel decision", got)
		}
	default:
		t.Fatal("Esc left the approval request unanswered")
	}
	m = runCommand(t, m, command, "Esc on the card sent no request")
	if len(caller.calls) == 0 {
		t.Fatal("Esc on the card sent no request")
	}
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.TurnInterruptParams)
	if !ok || last.method != "turn/interrupt" {
		t.Fatalf("Esc on the card sent %q %#v, want turn/interrupt", last.method, last.params)
	}
	return m, params
}

func TestEscOnCardOverOpenListInterruptsTheTurn(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	m.openList(&listPanel{kind: "models", title: "Models"})
	m, params := escOnCard(t, m, caller, `{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`)
	if want := (rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}); params != want {
		t.Fatalf("turn/interrupt params = %#v, want %#v", params, want)
	}
	if m.list == nil || m.thread.state != stateInterrupted {
		t.Fatalf("list open %v, state %q, want the list kept under the card and the interrupted state", m.list != nil, m.thread.state)
	}
}

func TestEscOnCardOfAnotherThreadInterruptsThatThread(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	m, params := escOnCard(t, m, caller, `{"threadId":"child","turnId":"turn-9","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`)
	if want := (rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}); params != want {
		t.Fatalf("turn/interrupt params = %#v, want %#v", params, want)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("state = %q, want the followed thread still running after another thread was interrupted", m.thread.state)
	}
}
