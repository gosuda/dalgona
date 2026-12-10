package agent

import (
	"maps"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func requireNoMailRecords(t *testing.T, records []event.Seqd) {
	t.Helper()
	for _, record := range records {
		if strings.HasPrefix(record.Event.Type(), "mail.") {
			t.Fatalf("fork journal holds %s at seq %d", record.Event.Type(), record.Seq)
		}
		if started, ok := record.Event.(event.TurnStarted); ok && started.MailHop != 0 {
			t.Fatalf("fork turn %s has mail_hop %d, want 0", started.TurnID, started.MailHop)
		}
	}
}

func requireEmptyMailState(t *testing.T, thread *Thread) {
	t.Helper()
	records, state, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	requireNoMailRecords(t, records)
	if state.Mail == nil {
		return
	}
	requireNoMailFold(t, *state.Mail)
	for turn, hop := range state.Mail.TurnHops {
		if hop != 0 {
			t.Fatalf("fork turn %s has causal hop %d, want 0", turn, hop)
		}
	}
}

func requireNoMailFold(t *testing.T, mail event.MailState) {
	t.Helper()
	if len(mail.Messages) != 0 || len(mail.Pairs) != 0 || mail.RunOnMail || mail.AutoTurns != 0 || mail.Held || mail.HeldReason != "" {
		t.Fatalf("fork mail state = %+v, want empty", mail)
	}
}

func deliveredTurns(events []event.Seqd) []string {
	var turns []string
	for _, record := range events {
		if settled, ok := record.Event.(event.MailSettled); ok && settled.Outcome == event.MailOutcomeDelivered {
			turns = append(turns, settled.RecipientTurnID)
		}
	}
	return turns
}

func mailedSource(t *testing.T, h *harness, sender *Thread) (*Thread, string) {
	t.Helper()
	source := h.start()
	if err := source.SetRunOnMail(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	deliverMailTurn(t, h, sender, source, "call-1")
	turns := turnIDs(h.events(source.ID()))
	if len(turns) != 1 {
		t.Fatalf("source turns = %v, want one automatic mail turn", turns)
	}
	mustMailOut(t, source, MailOutRequest{OriginTurnID: turns[0], OperationID: "reply-1", Text: "pong", To: recipientAddress(t, sender)})
	pending := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-2", Text: "ping again", To: recipientAddress(t, source)})
	if err := source.MailReceive(t.Context(), pending); err != nil {
		t.Fatal(err)
	}
	requireMailGuard(t, source, "", 1, 1)
	return source, turns[0]
}

func TestForkStartsWithEmptyMailState(t *testing.T) {
	h := newHarness(t)
	sender, _ := postTestThreads(t, h)
	source, mailTurn := mailedSource(t, h, sender)
	fork, err := source.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	requireEmptyMailState(t, fork)
	h.submit(fork, "forked prompt")
	h.waitIdle(fork)
	requireEmptyMailState(t, fork)
	if delivered := deliveredTurns(h.events(sender.ID())); len(delivered) != 1 || delivered[0] != mailTurn {
		t.Fatalf("sender delivered settlements name turns %v, want only the source turn %s", delivered, mailTurn)
	}
	requireMailGuard(t, source, "", 1, 1)
}

func TestForkBatchResetsChildMailHop(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) { h.cfg.Product = config.ProductDalgona })
	h.model.route = func(raw []byte) (response, bool) {
		if strings.Contains(string(raw), `"name":"yield"`) {
			return yieldData("done", `"done"`), true
		}
		return response{}, false
	}
	h.model.push(
		calls(call{id: "c1", name: "task", args: `{"prompt":"mail child"}`}),
		text("handled mail"),
	)
	source := h.start()
	mustSetRunOnMail(t, source, true)
	mustMailReceive(t, source, peerMail(recipientAddress(t, source), "7", 1000, 1, "spawn child"))
	mustRunMailTurn(t, source)
	h.waitIdle(source)

	sourceChildren := spawnedChildren(h.events(source.ID()))
	if len(sourceChildren) != 1 || sourceChildren[0].MailHop == 0 {
		t.Fatalf("source child.spawned = %+v, want one child with nonzero mail_hop", sourceChildren)
	}
	fork, err := source.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	requireEmptyMailState(t, fork)
	forkChildren := spawnedChildren(h.events(fork.ID()))
	if len(forkChildren) != 1 || forkChildren[0].ChildID != sourceChildren[0].ChildID || forkChildren[0].MailHop != 0 {
		t.Fatalf("fork child.spawned = %+v, want copied child %s with mail_hop 0", forkChildren, sourceChildren[0].ChildID)
	}
}

func TestForkAfterRevertKeepsBoundPromptVersions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	h.submit(thread, "first prompt")
	h.waitIdle(thread)
	if err := thread.Append(t.Context(), event.MemoryUpdated{Generation: 1, Content: "remembered"}); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "second prompt")
	h.waitIdle(thread)
	turns := turnIDs(h.events(thread.ID()))
	if err := thread.Revert(t.Context(), turns[0]); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "third prompt")
	h.waitIdle(thread)
	fork, err := thread.Fork(t.Context(), "")
	if err != nil {
		t.Fatalf("Fork after revert: %v", err)
	}
	_, state, err := fork.Records()
	if err != nil {
		t.Fatal(err)
	}
	if state.CurrentBaseGeneration != 1 || state.CurrentMemoryGeneration != 1 || state.MemoryVersions[1] != "remembered" {
		t.Fatalf("fork generations = base %d, memory %d %q; want 1, 1, remembered",
			state.CurrentBaseGeneration, state.CurrentMemoryGeneration, state.MemoryVersions[1])
	}
	if texts := h.promptTexts(fork, "forked prompt"); strings.Join(texts, "|") != "third prompt|forked prompt" {
		t.Fatalf("fork texts = %q", texts)
	}
}

func TestForkKeepsEveryBoundMemoryGeneration(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	if err := thread.Append(t.Context(), event.MemoryUpdated{Generation: 1, Content: "first memory"}); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "first prompt")
	h.waitIdle(thread)
	if err := thread.Append(t.Context(), event.MemoryUpdated{Generation: 2, Content: "second memory"}); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "second prompt")
	h.waitIdle(thread)
	_, source, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	fork, err := thread.Fork(t.Context(), "")
	if err != nil {
		t.Fatalf("Fork after two memory generations: %v", err)
	}
	_, state, err := fork.Records()
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(state.PromptBindings, source.PromptBindings) || !maps.Equal(state.MemoryVersions, source.MemoryVersions) {
		t.Fatalf("fork bindings %v versions %v, want %v %v", state.PromptBindings, state.MemoryVersions, source.PromptBindings, source.MemoryVersions)
	}
}

func TestForkKeepsAutomaticMailBodies(t *testing.T) {
	h := newHarness(t)
	recipient := h.start()
	mustSetRunOnMail(t, recipient, true)
	mustMailReceive(t, recipient, peerMail(recipientAddress(t, recipient), "5", 1000, 1, "forked body"))
	mustRunMailTurn(t, recipient)
	h.waitIdle(recipient)
	fork, err := recipient.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	h.submit(fork, "forked prompt")
	h.waitIdle(fork)
	requireRenderedOnce(t, h.model.request(h.model.count()-1), "forked body", "forked prompt")
}
