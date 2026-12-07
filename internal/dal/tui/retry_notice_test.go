package tui

import (
	"strings"
	"testing"
)

func retryNoticeModel(t *testing.T) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, notificationMsg{method: "error", params: []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"model request failed (retry, status 429); retry 1 in 2000 ms"}}`)})
	if !strings.Contains(m.notice, "retrying the turn, no action needed") || m.noticeError {
		t.Fatalf("retry notice = %q, error %t, want the retry notice as a plain notice", m.notice, m.noticeError)
	}
	return m
}

func turnCompleted(status string) notificationMsg {
	return notificationMsg{method: "turn/completed", params: []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"` + status + `"}}`)}
}

func TestRetryNoticeEndsWhenItsTurnCompletes(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			m := retryNoticeModel(t)
			m, _ = drive(t, m, turnCompleted(status))
			if m.notice != "" {
				t.Fatalf("notice after a %s turn = %q, want none", status, m.notice)
			}
			if row := stripANSI(m.liveRow()); strings.Contains(row, "retrying the turn") {
				t.Fatalf("live row after a %s turn = %q, want no retry notice", status, row)
			}
		})
	}
}

func TestFailedTurnKeepsItsFailureNotice(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m, _ = drive(t, m, notificationMsg{method: "error", params: []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"stream reset"}}`)})
	m, _ = drive(t, m, turnCompleted("failed"))
	if !strings.Contains(m.notice, "retry the turn, /resume t1, or /new") || !m.noticeError {
		t.Fatalf("notice after a failed turn = %q, error %t, want the failure notice", m.notice, m.noticeError)
	}
}

func TestTurnCompletionKeepsAnotherNotice(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m.noticef("queued follow-up 1 of 32")
	m, _ = drive(t, m, turnCompleted("completed"))
	if m.notice != "queued follow-up 1 of 32" {
		t.Fatalf("notice after the turn = %q, want the notice that replaced the retry notice", m.notice)
	}
}
