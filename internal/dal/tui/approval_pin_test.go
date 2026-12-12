package tui

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func assertShownID(t *testing.T, m model, want string) {
	t.Helper()
	if got := m.shownApprovalID(); got != want {
		t.Fatalf("shownApprovalID = %q, want %q", got, want)
	}
	if len(m.approvals) == 0 || m.approvals[0].shownID != want {
		t.Fatalf("approvals[0].shownID = %q, want %q", m.approvals[0].shownID, want)
	}
}

func assertApprovalDecision(t *testing.T, ch <-chan requestAnswer, want string) {
	t.Helper()
	got := <-ch
	resp, ok := got.value.(rpc.CommandExecutionRequestApprovalResponse)
	if !ok || resp.Decision != want {
		t.Fatalf("answer = %#v, want %q", got, want)
	}
}

func TestApprovalShownIDPinnedOnArrival(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	first, second, third := make(chan requestAnswer, 1), make(chan requestAnswer, 1), make(chan requestAnswer, 1)

	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/commandExecution/requestApproval",
		requestID: "r1",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","startedAtMs":1,"command":"go test ./..."}`),
		answer:    first,
	})
	assertShownID(t, m, "t1:r1")

	now = now.Add(decisionArmWindow)
	if !m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatal("first approval was not armed after 500ms")
	}

	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/fileChange/requestApproval",
		requestID: "r2",
		params:    []byte(`{"threadId":"child-1","turnId":"turn-2","itemId":"fc2","startedAtMs":2,"reason":"edit"}`),
		answer:    second,
	})
	assertShownID(t, m, "t1:r1")
	if m.approvals[0].requestID != "r1" || !m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatalf("second arrival disrupted pinned approval: head=%q armed=%v", m.approvals[0].requestID, m.decisionArmed(m.approvals[0].armedAt))
	}

	m.approvals[0], m.approvals[1] = m.approvals[1], m.approvals[0]
	m.syncShownApproval()
	assertShownID(t, m, "t1:r1")

	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/tool/requestUserInput",
		requestID: "q3",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"qi3","questions":[{"id":"q3","header":"Pick","question":"Choose one","options":[{"label":"A","description":"Option A"}]}]}`),
		answer:    third,
	})
	assertShownID(t, m, "t1:r1")
	if got := m.approvalPanel().id; got != "c1" {
		t.Fatalf("approvalPanel().id = %q, want %q", got, "c1")
	}
}

func TestQuestionPinsShownIDOnArrival(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	first := make(chan requestAnswer, 1)

	m.applyQuestion(serverRequestMsg{
		method:    "item/tool/requestUserInput",
		requestID: "q1",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"qi1","questions":[{"id":"q1","header":"Pick","question":"Choose one","options":[{"label":"A","description":"Option A"}]}]}`),
		answer:    first,
	})
	assertShownID(t, m, "t1:q1")
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatal("question armed immediately on arrival; want 500ms arming window")
	}
}

func TestApprovalArmingResetsOnShownIDSwitch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	first, second, third := make(chan requestAnswer, 1), make(chan requestAnswer, 1), make(chan requestAnswer, 1)

	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/commandExecution/requestApproval",
		requestID: "r1",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","startedAtMs":1,"command":"go test ./..."}`),
		answer:    first,
	})
	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/fileChange/requestApproval",
		requestID: "r2",
		params:    []byte(`{"threadId":"child-1","turnId":"turn-2","itemId":"fc2","startedAtMs":2,"reason":"edit"}`),
		answer:    second,
	})
	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/tool/requestUserInput",
		requestID: "q3",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"qi3","questions":[{"id":"q3","header":"Pick","question":"Choose one","options":[{"label":"A","description":"Option A"}]}]}`),
		answer:    third,
	})

	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press('y', 0, "y"))
	assertApprovalDecision(t, first, "accept")
	assertShownID(t, m, "child-1:r2")
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatal("second approval armed immediately on switch; want 500ms arming reset")
	}

	now = now.Add(decisionArmWindow - time.Millisecond)
	m, _ = drive(t, m, press('n', 0, "n"))
	if len(second) != 0 || m.shownApprovalID() != "child-1:r2" {
		t.Fatalf("second approval fired at 499ms: answers=%d shown=%q", len(second), m.shownApprovalID())
	}

	now = now.Add(time.Millisecond)
	m, _ = drive(t, m, press('n', 0, "n"))
	assertApprovalDecision(t, second, "decline")
	assertShownID(t, m, "t1:q3")
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatal("question card armed immediately on switch; want 500ms arming reset")
	}
}
