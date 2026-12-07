package agent

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func peerMail(to event.MailAddress, digit string, acceptedMS int64, hop uint8, text string) event.MailMessage {
	return event.MailMessage{
		ID:   "mail-" + strings.Repeat(digit, 64),
		From: event.MailAddress{SessionID: "peer-" + digit, AgentID: "main"},
		To:   to, PairSeq: 1, Text: text, Hop: hop, AcceptedMS: acceptedMS,
	}
}

func mustSetRunOnMail(t *testing.T, thread *Thread, enabled bool) {
	t.Helper()
	if err := thread.SetRunOnMail(t.Context(), enabled); err != nil {
		t.Fatal(err)
	}
}

func mustRunMailTurn(t *testing.T, thread *Thread) {
	t.Helper()
	if err := thread.RunMailTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func mustMailReceive(t *testing.T, recipient *Thread, messages ...event.MailMessage) {
	t.Helper()
	for _, message := range messages {
		if err := recipient.MailReceive(t.Context(), message); err != nil {
			t.Fatalf("MailReceive %s: %v", message.ID, err)
		}
	}
}

func consumptions(events []event.Seqd) []event.MailConsumed {
	var out []event.MailConsumed
	for _, item := range events {
		if consumed, ok := item.Event.(event.MailConsumed); ok {
			out = append(out, consumed)
		}
	}
	return out
}

func requireRenderedOnce(t *testing.T, request map[string]any, texts ...string) {
	t.Helper()
	rendered := strings.Join(userTexts(request), "\n")
	for _, text := range texts {
		if got := strings.Count(rendered, text); got != 1 {
			t.Fatalf("the request renders %q %d times, want 1:\n%s", text, got, rendered)
		}
	}
}

func TestMailPersonPromptIncorporatesPendingBatch(t *testing.T) {
	h := newHarness(t)
	recipient := h.start()
	to := recipientAddress(t, recipient)
	later := peerMail(to, "0", 2000, 1, "later body")
	earlier := peerMail(to, "f", 1000, 3, "earlier body")
	mustMailReceive(t, recipient, later, earlier)
	h.submit(recipient, "read the mail")
	h.waitIdle(recipient)
	events := h.events(recipient.ID())
	turn := turnIDs(events)[0]
	consumed := consumptions(events)
	if len(consumed) != 1 || !slices.Equal(consumed[0].IDs, []string{earlier.ID, later.ID}) || consumed[0].TurnID != turn || consumed[0].Hop != 3 {
		t.Fatalf("mail.consumed = %+v, want one batch [%s %s] in turn %s at hop 3", consumed, earlier.ID, later.ID, turn)
	}
	if auto := countType(events, "mail.auto_started"); auto != 0 {
		t.Fatalf("mail.auto_started events = %d, want 0 for a person prompt", auto)
	}
	requireRenderedOnce(t, h.model.request(0), "earlier body", "later body", "read the mail")
	h.submit(recipient, "next prompt")
	h.waitIdle(recipient)
	requireTurnHops(t, h, recipient, 3, 0)
	if again := consumptions(h.events(recipient.ID())); len(again) != 1 {
		t.Fatalf("mail.consumed events after the next prompt = %d, want 1", len(again))
	}
}

func TestMailAutomaticTurnRendersEachMessageOnce(t *testing.T) {
	h := newHarness(t)
	recipient := h.start()
	mustSetRunOnMail(t, recipient, true)
	to := recipientAddress(t, recipient)
	first, second := peerMail(to, "1", 1000, 1, "first body"), peerMail(to, "2", 2000, 2, "second body")
	mustMailReceive(t, recipient, first, second)
	mustRunMailTurn(t, recipient)
	h.waitIdle(recipient)
	requireRenderedOnce(t, h.model.request(0), "first body", "second body")
	prompt := userTexts(h.model.request(0))
	if last := prompt[len(prompt)-1]; !strings.Contains(last, first.ID) || !strings.Contains(last, second.ID) {
		t.Fatalf("the automatic prompt %q does not name both message ids", last)
	}
	requireTurnHops(t, h, recipient, 2)
}

func TestMailAutomaticTurnRendersMailOffTheActivePath(t *testing.T) {
	h := newHarness(t)
	recipient, turns := h.twoTurns()
	mustMailReceive(t, recipient, peerMail(recipientAddress(t, recipient), "3", 1000, 1, "stranded body"))
	if err := recipient.Revert(t.Context(), turns[1]); err != nil {
		t.Fatal(err)
	}
	mustSetRunOnMail(t, recipient, true)
	mustRunMailTurn(t, recipient)
	h.waitIdle(recipient)
	requireRenderedOnce(t, h.model.request(h.model.count()-1), "stranded body")
}

func reopenThread(t *testing.T, h *harness, id string) *Thread {
	t.Helper()
	if err := errors.Join(h.host.Close(), h.journal.Close()); err != nil {
		t.Fatal(err)
	}
	thread, err := h.reopen(h.home).Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

func requireRunOnMail(t *testing.T, thread *Thread, enabled bool, autoTurns uint8, pending int) {
	t.Helper()
	snapshot, err := thread.MailSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RunOnMail != enabled || snapshot.AutoTurns != autoTurns || len(snapshot.Pending) != pending {
		t.Fatalf("snapshot = run-on-mail %v, auto turns %d, pending %d; want %v, %d, %d",
			snapshot.RunOnMail, snapshot.AutoTurns, len(snapshot.Pending), enabled, autoTurns, pending)
	}
}

func TestMailRunOnMailToggleSurvivesRestart(t *testing.T) {
	h := newHarness(t)
	recipient := h.start()
	id := recipient.ID()
	message := peerMail(recipientAddress(t, recipient), "4", 1000, 1, "wake up")
	mustMailReceive(t, recipient, message)
	mustRunMailTurn(t, recipient)
	if started := countType(h.events(id), "turn.started"); started != 0 || h.model.count() != 0 {
		t.Fatalf("turn.started = %d, model requests = %d with run-on-mail off; want 0", started, h.model.count())
	}
	mustSetRunOnMail(t, recipient, true)
	mustSetRunOnMail(t, recipient, true)
	if sets := countType(h.events(id), "mail.run_set"); sets != 1 {
		t.Fatalf("mail.run_set events = %d, want 1 for a repeated toggle", sets)
	}
	recipient = reopenThread(t, h, id)
	requireRunOnMail(t, recipient, true, 0, 1)
	mustMailReceive(t, recipient, message)
	if received := countType(h.events(id), "mail.received"); received != 1 {
		t.Fatalf("mail.received events after a redelivery = %d, want 1", received)
	}
	mustRunMailTurn(t, recipient)
	h.waitIdle(recipient)
	mustSetRunOnMail(t, recipient, false)
	recipient = reopenThread(t, h, id)
	requireRunOnMail(t, recipient, false, 1, 0)
	mustMailReceive(t, recipient, message)
	h.submit(recipient, "after the restart")
	h.waitIdle(recipient)
	events := h.events(id)
	if consumed, auto := len(consumptions(events)), countType(events, "mail.auto_started"); consumed != 1 || auto != 1 {
		t.Fatalf("mail.consumed = %d, mail.auto_started = %d; want 1 each", consumed, auto)
	}
}
