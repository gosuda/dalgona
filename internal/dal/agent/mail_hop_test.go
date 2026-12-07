package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func turnHops(events []event.Seqd) []uint8 {
	var hops []uint8
	for _, item := range events {
		if started, ok := item.Event.(event.TurnStarted); ok {
			hops = append(hops, started.MailHop)
		}
	}
	return hops
}

func requireTurnHops(t *testing.T, h *harness, thread *Thread, want ...uint8) {
	t.Helper()
	got := turnHops(h.events(thread.ID()))
	if len(got) != len(want) {
		t.Fatalf("turn hops = %v, want %v; events: %v", got, want, h.types(thread.ID()))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("turn hops = %v, want %v", got, want)
		}
	}
}

func mailAtHopThree(t *testing.T, sender, recipient *Thread, operation string) event.MailMessage {
	t.Helper()
	mustMailAdvance(t, sender, "turn-1", 2)
	message := mustMailOut(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: operation, Text: "ping " + operation, To: recipientAddress(t, recipient),
	})
	if message.Hop != 3 {
		t.Fatalf("fixture mail hop = %d, want 3", message.Hop)
	}
	return message
}

func runMailTurnAtHopThree(t *testing.T, h *harness, sender, recipient *Thread) {
	t.Helper()
	if err := recipient.SetRunOnMail(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := recipient.MailReceive(t.Context(), mailAtHopThree(t, sender, recipient, "call-1")); err != nil {
		t.Fatal(err)
	}
	if err := recipient.RunMailTurn(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(recipient)
}

func requirePostHop(t *testing.T, from, to *Thread, turnID string, want uint8) {
	t.Helper()
	posted := mustMailOut(t, from, MailOutRequest{OriginTurnID: turnID, OperationID: "reply-" + turnID, Text: "pong", To: recipientAddress(t, to)})
	if posted.Hop != want {
		t.Fatalf("post from turn %s has hop %d, want %d", turnID, posted.Hop, want)
	}
}

func TestMailHopContinuationTurnInherits(t *testing.T) {
	ctx := t.Context()
	h, recipient, _ := lateSteerHarness(t, func(th *Thread) {
		_ = th.Submit(ctx, Input{Kind: InputSteer, Text: "follow up"})
	})
	sender, _ := postTestThreads(t, h)
	h.model.push(text("mail read"), text("steered done"))
	runMailTurnAtHopThree(t, h, sender, recipient)
	requireTurnHops(t, h, recipient, 3, 3)
	turns := turnIDs(h.events(recipient.ID()))
	requirePostHop(t, recipient, sender, turns[1], 4)
}

func TestMailHopAdvisorContinuationInherits(t *testing.T) {
	h := newHarness(t)
	sender, _ := postTestThreads(t, h)
	recipient := h.start()
	runMailTurnAtHopThree(t, h, sender, recipient)
	delivery, err := recipient.Deliver(t.Context(), blocker(DeliveryContinue, 1))
	if err != nil || delivery != DeliveryContinue {
		t.Fatalf("delivery = %q, %v", delivery, err)
	}
	h.waitIdle(recipient)
	requireTurnHops(t, h, recipient, 3, 3)
	turns := turnIDs(h.events(recipient.ID()))
	requirePostHop(t, recipient, sender, turns[1], 4)
}

func TestMailHopChildTurnsInherit(t *testing.T) {
	h := newHarness(t)
	script := newChildScript(map[string][]response{"child a": {text("first answer"), text("second answer")}})
	h.model.route = script.route
	h.model.push(calls(call{id: "ta", name: "task", args: `{"prompt":"child a"}`}), text("parent done"))
	sender, _ := postTestThreads(t, h)
	parent := h.start()
	runMailTurnAtHopThree(t, h, sender, parent)
	requireTurnHops(t, h, parent, 3)
	var spawned []event.ChildSpawned
	for _, item := range h.events(parent.ID()) {
		if child, ok := item.Event.(event.ChildSpawned); ok {
			spawned = append(spawned, child)
		}
	}
	if len(spawned) != 1 || spawned[0].MailHop != 3 {
		t.Fatalf("child.spawned = %+v, want one child at mail_hop 3", spawned)
	}
	child, err := h.host.Resume(t.Context(), spawned[0].ChildID)
	if err != nil {
		t.Fatal(err)
	}
	requireTurnHops(t, h, child, 3, 3)
}

func TestMailRenderedMidTurnAdvancesHop(t *testing.T) {
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(calls(call{id: "c1", name: "exec", args: `{"command":"` + holdCommand(1) + `"}`}), text("done"))
	sender, _ := postTestThreads(t, h)
	recipient := h.start()
	h.submit(recipient, "run it")
	h.waitEvent(recipient.ID(), func(e event.Event) bool {
		started, ok := e.(event.ToolStarted)
		return ok && started.CallID == "c1"
	})
	message := mailAtHopThree(t, sender, recipient, "call-1")
	if err := recipient.MailReceive(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(recipient)
	requireTurnHops(t, h, recipient, 0)
	turn := turnIDs(h.events(recipient.ID()))[0]
	if rendered := strings.Join(userTexts(h.model.request(1)), "|"); !strings.Contains(rendered, "ping call-1") {
		t.Fatalf("the second request does not render the mail: %q", rendered)
	}
	advanced, advancedSeq, replySeq := hopAdvances(h.events(recipient.ID()))
	if len(advanced) != 1 || advanced[0].TurnID != turn || advanced[0].Hop != 3 {
		t.Fatalf("mail.hop_advanced = %+v, want one event for turn %s at hop 3", advanced, turn)
	}
	if advancedSeq > replySeq {
		t.Fatalf("mail.hop_advanced at seq %d follows the reply at seq %d", advancedSeq, replySeq)
	}
	requirePostHop(t, recipient, sender, turn, 4)
}

func hopAdvances(events []event.Seqd) ([]event.MailHopAdvanced, uint64, uint64) {
	var advanced []event.MailHopAdvanced
	var advancedSeq, replySeq uint64
	for _, item := range events {
		switch value := item.Event.(type) {
		case event.MailHopAdvanced:
			advanced = append(advanced, value)
			advancedSeq = item.Seq
		case event.AssistantMessage:
			replySeq = item.Seq
		}
	}
	return advanced, advancedSeq, replySeq
}
