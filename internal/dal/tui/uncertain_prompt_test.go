package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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
		if m.thread.state == stateFailed || !m.noticeError || strings.Contains(strings.ToLower(m.notice), "retry") {
			t.Fatalf("%s: uncertain delivery was treated as a rejection: %s, %q", op, m.thread.state, m.notice)
		}
		assertContains(t, m.notice, "outcome unknown", "/resume", "before resending", "history")
	}
}

func TestExplicitUnknownOutcomeNeverRestoresOrRequeues(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"send", "steer", "followup"} {
		m := linkedModel()
		m.thread.title = "Review estimates"
		m.input.composer.SetValue("new draft")
		m.queue = []followup{{text: "later"}}
		m.applyResult(resultMsg{op: op, text: "already sent", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)})
		if m.input.composer.Value() != "new draft" || len(m.queue) != 1 || m.queue[0].text != "later" {
			t.Fatalf("%s restored text with an unknown effect: composer %q, queue %v", op, m.input.composer.Value(), m.queue)
		}
		assertContains(t, m.notice, "outcome unknown", "/resume", "Review estimates", "before resending", "history")
	}
}

func TestUnknownDeliveryStaysHeldAcrossIdle(t *testing.T) {
	t.Parallel()
	for _, reply := range []resultMsg{
		{op: "send", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)},
		{op: "followup", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)},
		{op: "send", value: new(rpc.TurnStartResponse)},
		{op: "followup", value: new(rpc.TurnStartResponse)},
	} {
		op := reply.op
		client := new(deliveryCaller)
		m := panelPicker(t, client)
		m.queue = queued("held")
		reply.text = "uncertain"
		m, _ = drive(t, m, reply)
		assertContains(t, m.View().WindowTitle, "Unknown")
		assertContains(t, m.notice, "/resume")
		m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":4}`)))
		assertContains(t, m.View().WindowTitle, "Unknown")
		m = deliverEvent(t, typeText(t, m, "later"), press(tea.KeyEnter, tea.ModAlt, ""))
		if sent := startedDrafts(t, client); len(sent) != 0 {
			t.Fatalf("%s: idle released an unconfirmed queue: %q", op, sent)
		}
		m = deliverEvent(t, m, press(tea.KeyEnter, 0, ""))
		if sent := startedDrafts(t, client); len(sent) != 1 || sent[0] != "t1:held" {
			t.Fatalf("%s: explicit release sent %q instead of the first held draft", op, sent)
		}
		if left := queuedTexts(m.queue); len(left) != 1 || left[0] != "later" {
			t.Fatalf("%s: release must leave the later draft queued, got %q", op, left)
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
