package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestShellCounts(t *testing.T) {
	for _, tc := range []struct {
		n        int
		queue    string
		requests string
	}{
		{0, "0 follow-ups queued", "0 requests"},
		{1, "1 follow-up queued", "1 request"},
		{21, "21 follow-ups queued", "21 requests"},
	} {
		if got := messages.FollowUps(tc.n); got != tc.queue {
			t.Errorf("FollowUps(%d) = %q, want %q", tc.n, got, tc.queue)
		}
		if got := messages.Requests(tc.n); got != tc.requests {
			t.Errorf("Requests(%d) = %q, want %q", tc.n, got, tc.requests)
		}
	}
}

func TestUnconfirmedPreservesValuesAndDistinguishesReceipt(t *testing.T) {
	u := messages.Unconfirmed{Endpoint: "서울/{action}", Action: "send ملف {endpoint} %s"}
	const thread = "서울/{action} lost the connection before confirming whether it could send ملف {endpoint} %s. Check the thread before sending it again."
	const receipt = "서울/{action} lost the connection before confirming whether it could send ملف {endpoint} %s. Check its receipt before sending again."
	if got := u.CheckThread(); got != thread {
		t.Errorf("CheckThread() = %q, want %q", got, thread)
	}
	if got := u.CheckReceipt(); got != receipt {
		t.Errorf("CheckReceipt() = %q, want %q", got, receipt)
	}
	if got := (messages.Unconfirmed{}).CheckThread(); got != "The endpoint lost the connection before confirming whether it could complete the operation. Check the thread before sending it again." {
		t.Errorf("unnamed operation: %q", got)
	}
	if got := (messages.Unconfirmed{Endpoint: " \t", Action: "\u3000"}).CheckReceipt(); got != "The endpoint lost the connection before confirming whether it could complete the operation. Check its receipt before sending again." {
		t.Errorf("blank operation: %q", got)
	}
}

func TestInterruptFailed(t *testing.T) {
	for _, tc := range []struct {
		cause string
		want  string
	}{
		{"", "Interrupt failed: no cause was reported."},
		{" \t", "Interrupt failed: no cause was reported."},
		{"  응답 없음 {cause} 50% ", "Interrupt failed:   응답 없음 {cause} 50% "},
	} {
		if got := messages.InterruptFailed(tc.cause); got != tc.want {
			t.Errorf("InterruptFailed(%q) = %q, want %q", tc.cause, got, tc.want)
		}
	}
}
