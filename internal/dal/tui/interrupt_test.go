package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const wantInterruptNotice = "interrupt requested; wait for turn completion before sending"

func liveTurnModel(t *testing.T, caller caller) model {
	t.Helper()
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, turnStartedMsg())
	return m
}

func TestSecondEscShowsTheInterruptAtOnce(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m = firstEscArms(t, m, caller)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	if command == nil {
		t.Fatal("the second Esc sent no request")
	}
	if m.notice != wantInterruptNotice || m.noticeError {
		t.Fatalf("notice before the reply = %q, error %t, want %q", m.notice, m.noticeError, wantInterruptNotice)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("state before the reply = %q, want running", m.thread.state)
	}
	m = runCommand(t, m, command, "the second Esc sent no request")
	last := caller.calls[len(caller.calls)-1]
	params, _ := last.params.(rpc.TurnInterruptParams)
	if last.method != "turn/interrupt" || params.TurnID != "turn-1" || m.thread.state != stateInterrupted {
		t.Fatalf("call %q %+v, state %q, want turn/interrupt for turn-1 and stopped", last.method, last.params, m.thread.state)
	}
}

func TestFailedInterruptNamesHowToTryAgain(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	m, _ = drive(t, m, resultMsg{op: "interrupt", turnID: "turn-1", err: errors.New("turn turn-1 is not running")})
	want := "Interrupt failed: turn turn-1 is not running. If the turn is still running, press Esc twice."
	if m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, error %t, want %q as an error", m.notice, m.noticeError, want)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("state after a failed interrupt = %q, want running", m.thread.state)
	}
	assertShown(t, m, want)
}

func TestFailedInterruptOfAnEarlierTurnShowsNothing(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	m, _ = drive(t, m, resultMsg{op: "interrupt", turnID: "turn-old", err: errors.New("turn turn-old is not running")})
	if m.notice != "" || m.thread.state != stateRunning {
		t.Fatalf("notice %q, state %q after a failed interrupt of an earlier turn, want none and running", m.notice, m.thread.state)
	}
}

func TestFailedInterruptSentBeforeTheTurnIdWasKnownShowsTheFailure(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	m, _ = drive(t, m, resultMsg{op: "interrupt", err: errors.New("missing turnId")})
	want := "Interrupt failed: missing turnId. If the turn is still running, press Esc twice."
	if m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, error %t, want %q as an error", m.notice, m.noticeError, want)
	}
}
