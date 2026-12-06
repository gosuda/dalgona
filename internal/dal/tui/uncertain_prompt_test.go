package tui

import (
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func linkedModel() model {
	m := runningModel(new(fakeCaller))
	m.conn.link = Link{Endpoint: "proof", Generation: 1}
	m.conn.threadOpen = true
	return m
}

func TestPromptLostOnAMachineLinkIsNotRestored(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"send", "steer", "followup"} {
		m := linkedModel()
		m, _ = drive(t, m, resultMsg{op: op, text: "rm -rf build", err: errors.New("the machine connection has ended")})
		if got := m.input.composer.Value(); got != "" || len(m.queue) != 0 {
			t.Fatalf("%s: draft %q and queue %q, want neither refilled with a prompt whose outcome is unknown", op, got, queuedTexts(m.queue))
		}
		if m.thread.state != stateFailed {
			t.Fatalf("%s: state = %q, want %q", op, m.thread.state, stateFailed)
		}
		if want := op + " outcome unknown; inspect the thread before sending again. The text is in history."; m.notice != want || !m.noticeError {
			t.Fatalf("%s: notice = %q (error %v), want error notice %q", op, m.notice, m.noticeError, want)
		}
	}
}

func TestPromptRejectedOnAMachineLinkIsRestored(t *testing.T) {
	t.Parallel()
	rejected := &rpc.RPCError{Code: -32600, Message: "thread is busy"}
	m := linkedModel()
	m, _ = drive(t, m, resultMsg{op: "send", text: "first", err: rejected})
	if got := m.input.composer.Value(); got != "first" {
		t.Fatalf("draft after a rejected send = %q, want the text restored", got)
	}
	m = linkedModel()
	m, _ = drive(t, m, resultMsg{op: "steer", text: "second", err: rejected})
	if got := m.input.composer.Value(); got != "second" {
		t.Fatalf("draft after a rejected steer = %q, want the text restored", got)
	}
	m = linkedModel()
	m, _ = drive(t, m, resultMsg{op: "followup", text: "third", err: rejected})
	if got := queuedTexts(m.queue); len(got) != 1 || got[0] != "third" {
		t.Fatalf("queue after a rejected follow-up = %q, want the follow-up restored", got)
	}
}
