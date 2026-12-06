package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
)

func postTestThreads(t *testing.T, h *harness) (*Thread, *Thread) {
	t.Helper()
	sender := h.start()
	recipient := h.start()
	ctx := t.Context()
	for _, thread := range []*Thread{sender, recipient} {
		if err := thread.Append(ctx, event.TurnStarted{TurnID: "turn-1"}); err != nil {
			t.Fatal(err)
		}
	}
	return sender, recipient
}

func recipientAddress(t *testing.T, recipient *Thread) event.MailAddress {
	t.Helper()
	_, state, err := recipient.Records()
	if err != nil {
		t.Fatal(err)
	}
	return event.MailAddress{SessionID: state.SessionID, AgentID: "main"}
}

func assertJournalMasked(t *testing.T, records []event.Seqd, secret, owner string) {
	t.Helper()
	for _, record := range records {
		encoded, encodeErr := event.Encode(record.Event)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("%s for %s carry the raw secret", owner, record.Event.Type())
		}
	}
}

func TestMailMaskBeforePersistence(t *testing.T) {
	secret := "token-abcdefgh1234"
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	sender, recipient := postTestThreads(t, h)
	ctx := t.Context()
	message, err := sender.MailOut(ctx, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-1",
		Text: "deploy with " + secret + " now",
		To:   recipientAddress(t, recipient),
	})
	if err != nil {
		t.Fatalf("MailOut: %v", err)
	}
	if strings.Contains(message.Text, secret) {
		t.Fatal("returned message carries the raw secret")
	}
	if recvErr := recipient.MailReceive(ctx, message); recvErr != nil {
		t.Fatalf("MailReceive: %v", recvErr)
	}
	records, _, err := recipient.Records()
	if err != nil {
		t.Fatal(err)
	}
	assertJournalMasked(t, records, secret, "journal bytes")
	senderRecords, _, err := sender.Records()
	if err != nil {
		t.Fatal(err)
	}
	assertJournalMasked(t, senderRecords, secret, "sender journal bytes")
}

func mustMailOut(t *testing.T, sender *Thread, req MailOutRequest) event.MailMessage {
	t.Helper()
	message, err := sender.MailOut(t.Context(), req)
	if err != nil {
		t.Fatalf("MailOut: %v", err)
	}
	return message
}

func expectMailOutErr(t *testing.T, sender *Thread, req MailOutRequest, want, label string) {
	t.Helper()
	_, err := sender.MailOut(t.Context(), req)
	if err == nil || err.Error() != want {
		t.Fatalf("%s err = %v, want %s", label, err, strings.TrimPrefix(want, "post: "))
	}
}

func TestMailIdentityConflict(t *testing.T) {
	sender, to := mailConflictFixture(t)
	first := mustMailOut(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-1", Text: "first body", To: to,
	})
	retry := mustMailOut(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-1", Text: "first body", To: to,
	})
	if retry.ID != first.ID || retry.PairSeq != first.PairSeq {
		t.Fatalf("retry = %+v, want identical to %+v", retry, first)
	}
	expectMailOutErr(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-1", Text: "different body", To: to,
	}, "post: message id conflict", "changed payload")
	other := mustMailOut(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-2", Text: "different body", To: to,
	})
	if other.ID == first.ID {
		t.Fatal("new operation must mint a new id")
	}
	if other.PairSeq != first.PairSeq+1 {
		t.Fatalf("pair seq = %d, want %d", other.PairSeq, first.PairSeq+1)
	}
	expectMailOutErr(t, sender, MailOutRequest{
		OriginTurnID: "turn-9", OperationID: "call-3", Text: "stray turn", To: to,
	}, "post: invalid originating operation", "foreign turn")
}

func mailConflictFixture(t *testing.T) (*Thread, event.MailAddress) {
	t.Helper()
	sender, recipient := postTestThreads(t, newHarness(t))
	return sender, recipientAddress(t, recipient)
}

const mailHeldSentence = "Mail held: 4 automatic mail turns reached; send a message to continue"

func deliverMailTurn(t *testing.T, h *harness, sender, recipient *Thread, operation string) {
	t.Helper()
	message := mustMailOut(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: operation, Text: "ping " + operation, To: recipientAddress(t, recipient),
	})
	if err := recipient.MailReceive(t.Context(), message); err != nil {
		t.Fatalf("MailReceive %s: %v", operation, err)
	}
	if err := recipient.RunMailTurn(t.Context()); err != nil {
		t.Fatalf("RunMailTurn %s: %v", operation, err)
	}
	h.waitIdle(recipient)
}

func requireMailTurns(t *testing.T, h *harness, recipient *Thread, held int) {
	t.Helper()
	events := h.events(recipient.ID())
	started, auto := countType(events, "turn.started"), countType(events, "mail.auto_started")
	if started != 4 || auto != 4 || h.model.count() != 4 {
		t.Fatalf("turn.started = %d, mail.auto_started = %d, model requests = %d, want 4 each", started, auto, h.model.count())
	}
	if got := countType(events, "mail.held"); got != held {
		t.Fatalf("mail.held events = %d, want %d; events: %v", got, held, h.types(recipient.ID()))
	}
}

func requireMailGuard(t *testing.T, recipient *Thread, reason string, autoTurns uint8, pending int) {
	t.Helper()
	snapshot, err := recipient.MailSnapshot(t.Context())
	if err != nil {
		t.Fatalf("MailSnapshot: %v", err)
	}
	if snapshot.HeldReason != reason || snapshot.AutoTurns != autoTurns || len(snapshot.Pending) != pending {
		t.Fatalf("snapshot = reason %q, auto turns %d, pending %d; want %q, %d, %d",
			snapshot.HeldReason, snapshot.AutoTurns, len(snapshot.Pending), reason, autoTurns, pending)
	}
}

func TestMailFifthAutomaticTurnStaysHeld(t *testing.T) {
	h := newHarness(t)
	first, second := postTestThreads(t, h)
	recipient := h.start()
	if err := recipient.SetRunOnMail(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	deliverMailTurn(t, h, first, recipient, "call-1")
	deliverMailTurn(t, h, second, recipient, "call-2")
	deliverMailTurn(t, h, first, recipient, "call-3")
	deliverMailTurn(t, h, second, recipient, "call-4")
	requireMailTurns(t, h, recipient, 0)
	deliverMailTurn(t, h, first, recipient, "call-5")
	deliverMailTurn(t, h, second, recipient, "call-6")
	requireMailTurns(t, h, recipient, 1)
	requireMailGuard(t, recipient, mailHeldSentence, 4, 2)
	h.submit(recipient, "continue")
	h.waitIdle(recipient)
	requireMailGuard(t, recipient, "", 0, 0)
}

func expectMailAdvanceErr(t *testing.T, thread *Thread, turnID string, hop uint8, want string) {
	t.Helper()
	err := thread.MailAdvanceHop(t.Context(), turnID, hop)
	if err == nil || err.Error() != want {
		t.Fatalf("MailAdvanceHop(%s, %d) err = %v, want %s", turnID, hop, err, want)
	}
}

func mustMailAdvance(t *testing.T, thread *Thread, turnID string, hop uint8) {
	t.Helper()
	if err := thread.MailAdvanceHop(t.Context(), turnID, hop); err != nil {
		t.Fatalf("MailAdvanceHop(%s, %d): %v", turnID, hop, err)
	}
}

func TestMailAdvanceHopBoundTurn(t *testing.T) {
	h := newHarness(t)
	sender, recipient := postTestThreads(t, h)
	to := recipientAddress(t, recipient)
	first := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-1", Text: "one", To: to})
	if first.Hop != 1 {
		t.Fatalf("first post hop = %d, want 1", first.Hop)
	}
	mustMailAdvance(t, sender, "turn-1", 3)
	second := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-2", Text: "two", To: to})
	if second.Hop != 4 {
		t.Fatalf("post hop after advance to 3 = %d, want 4", second.Hop)
	}
	mustMailAdvance(t, sender, "turn-1", 2)
	mustMailAdvance(t, sender, "turn-1", 3)
	third := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-3", Text: "three", To: to})
	if third.Hop != 4 {
		t.Fatalf("post hop after a lower advance = %d, want 4", third.Hop)
	}
	expectMailAdvanceErr(t, sender, "turn-2", 5, "post: recipient turn changed")
	if err := sender.Append(t.Context(), event.TurnCompleted{TurnID: "turn-1", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	expectMailAdvanceErr(t, sender, "turn-1", 5, "post: recipient turn changed")
	if advanced := countType(h.events(sender.ID()), "mail.hop_advanced"); advanced != 1 {
		t.Fatalf("mail.hop_advanced events = %d, want 1", advanced)
	}
}

func TestMailHopLimit(t *testing.T) {
	sender, recipient := postTestThreads(t, newHarness(t))
	to := recipientAddress(t, recipient)
	mustMailAdvance(t, sender, "turn-1", 7)
	last := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-1", Text: "at the limit", To: to})
	if last.Hop != 8 {
		t.Fatalf("post hop after advance to 7 = %d, want 8", last.Hop)
	}
	expectMailAdvanceErr(t, sender, "turn-1", 9, "post: hop limit is 8")
	mustMailAdvance(t, sender, "turn-1", 8)
	expectMailOutErr(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-2", Text: "over the limit", To: to,
	}, "post: hop limit is 8", "post above hop 8")
	over := last
	over.Hop = 9
	if err := recipient.MailReceive(t.Context(), over); err == nil || err.Error() != "post: hop limit is 8" {
		t.Fatalf("receive at hop 9 err = %v, want post: hop limit is 8", err)
	}
	if received := countType(mustRecords(t, recipient), "mail.received"); received != 0 {
		t.Fatalf("mail.received events = %d, want 0", received)
	}
}

func mustRecords(t *testing.T, thread *Thread) []event.Seqd {
	t.Helper()
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func TestMailPostRefusesUnknownReplyTo(t *testing.T) {
	h := newHarness(t)
	sender, recipient := postTestThreads(t, h)
	third := h.start()
	if err := third.Append(t.Context(), event.TurnStarted{TurnID: "turn-1"}); err != nil {
		t.Fatal(err)
	}
	to := recipientAddress(t, recipient)
	foreign := mustMailOut(t, third, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-1", Text: "between others", To: to})
	if err := recipient.MailReceive(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{
		"an id that no message has":     "mail-" + strings.Repeat("0", 64),
		"an id of another pair":         foreign.ID,
		"a value that is not a mail id": "turn-1",
	}
	for label, replyTo := range refused {
		expectMailOutErr(t, sender, MailOutRequest{
			OriginTurnID: "turn-1", OperationID: "call-" + label, Text: "reply", ReplyTo: replyTo, To: to,
		}, "post: unknown reply_to", label)
	}
	if outgoing := countType(mustRecords(t, sender), "mail.outgoing"); outgoing != 0 {
		t.Fatalf("mail.outgoing events after refused posts = %d, want 0", outgoing)
	}
	sent := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-1", Text: "first", To: to})
	own := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-2", Text: "more", ReplyTo: sent.ID, To: to})
	received := mustMailOut(t, recipient, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-1", Text: "answer", ReplyTo: foreign.ID, To: recipientAddress(t, third),
	})
	if own.ReplyTo != sent.ID || received.ReplyTo != foreign.ID {
		t.Fatalf("reply_to = %q and %q, want %q and %q", own.ReplyTo, received.ReplyTo, sent.ID, foreign.ID)
	}
}

func TestMailMaskingFailureRecordsNothing(t *testing.T) {
	const secret = "token-abcdefgh1234"
	authHome := filepath.Join(t.TempDir(), "auth")
	store, err := auth.NewWithPatterns(authHome, []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	sender, recipient := postTestThreads(t, h)
	to := recipientAddress(t, recipient)
	incoming := mustMailOut(t, sender, MailOutRequest{OriginTurnID: "turn-1", OperationID: "call-1", Text: "plain", To: to})
	incoming.Text = "deploy with " + secret
	before := [2]string{h.journalBytes(sender.ID()), h.journalBytes(recipient.ID())}
	breakAuthHome(t, authHome)
	expectMailOutErr(t, sender, MailOutRequest{
		OriginTurnID: "turn-1", OperationID: "call-2", Text: "deploy with " + secret, To: to,
	}, "post: masking failed", "post with a failing mask")
	if err := recipient.MailReceive(t.Context(), incoming); err == nil || err.Error() != "post: masking failed" {
		t.Fatalf("receive with a failing mask err = %v, want post: masking failed", err)
	}
	after := [2]string{h.journalBytes(sender.ID()), h.journalBytes(recipient.ID())}
	if after != before {
		t.Fatalf("a journal changed after a masking failure:\n%s\n%s", after[0], after[1])
	}
	if strings.Contains(after[0]+after[1], secret) {
		t.Fatal("a journal holds the raw secret")
	}
}
