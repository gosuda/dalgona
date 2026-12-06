package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func interruptedRecipient(t *testing.T) (*harness, *Thread) {
	t.Helper()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"` + holdCommand(30) + `"}`}), text("after the stop"))
	recipient := h.start()
	mustSetRunOnMail(t, recipient, true)
	h.submit(recipient, "long work")
	h.waitEvent(recipient.ID(), func(e event.Event) bool {
		started, ok := e.(event.ToolStarted)
		return ok && started.CallID == "c1"
	})
	recipient.Interrupt()
	h.waitIdle(recipient)
	return h, recipient
}

func TestMailAutomaticTurnStaysStoppedAfterInterrupt(t *testing.T) {
	h, recipient := interruptedRecipient(t)
	id := recipient.ID()
	message := peerMail(recipientAddress(t, recipient), "5", 1000, 1, "after the stop body")
	mustMailReceive(t, recipient, message)
	mustRunMailTurn(t, recipient)
	if started := countType(h.events(id), "turn.started"); started != 1 {
		t.Fatalf("turn.started = %d after an interrupt and a mail delivery; want 1", started)
	}
	requireMailHeld(t, recipient, 1, MailHeldInterrupted)
	recipient = reopenThread(t, h, id)
	mustRunMailTurn(t, recipient)
	if started := countType(h.events(id), "turn.started"); started != 1 {
		t.Fatalf("turn.started = %d after a restart; want 1", started)
	}
	requireMailHeld(t, recipient, 1, MailHeldInterrupted)
	h.submit(recipient, "carry on")
	h.waitIdle(recipient)
	events := h.events(id)
	turns := turnIDs(events)
	consumed := consumptions(events)
	if len(turns) != 2 || len(consumed) != 1 || consumed[0].TurnID != turns[1] || consumed[0].IDs[0] != message.ID {
		t.Fatalf("turns %v, mail.consumed %+v; want the queued mail consumed by the person turn %v", turns, consumed, turns)
	}
	if auto := countType(events, "mail.auto_started"); auto != 0 {
		t.Fatalf("mail.auto_started = %d, want 0", auto)
	}
	requireMailHeld(t, recipient, 0, "")
}

func requireMailHeld(t *testing.T, thread *Thread, pending int, reason string) {
	t.Helper()
	snapshot, err := thread.MailSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Pending) != pending || snapshot.HeldReason != reason {
		t.Fatalf("snapshot = pending %d, held %q; want %d, %q", len(snapshot.Pending), snapshot.HeldReason, pending, reason)
	}
}
