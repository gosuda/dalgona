package orchestrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

type postFixture struct {
	host *agent.Host
	svc  *Postbox
	a    *agent.Thread
	b    *agent.Thread
	c    *agent.Thread
	idA  string
	idB  string
	idC  string
}

func testFixture(t *testing.T) *postFixture {
	t.Helper()
	home := t.TempDir()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := agent.HostConfig{
		Journal: store,
		Config: config.Config{
			Home: home, Cwd: home, Model: "openai/gpt-test",
			Approval: config.ApprovalAuto, Sandbox: config.SandboxConfig{Mode: config.SandboxOff}, Product: config.ProductDalgona,
		},
		Providers: func(agent.RetryFunc) (*model.Registry, error) { return model.NewRegistry(), nil },
		Tools:     func(context.Context, string, string) ([]tool.Tool, error) { return nil, nil },
		Runner: func(_ context.Context, id, _ string) (runner.Runner, error) {
			return runner.NewLocal(filepath.Join(home, id))
		},
	}
	host, err := agent.NewHost(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	ctx := context.Background()
	fx := &postFixture{host: host}
	for _, slot := range []*struct {
		thread **agent.Thread
		id     *string
	}{{&fx.a, &fx.idA}, {&fx.b, &fx.idB}, {&fx.c, &fx.idC}} {
		started, startErr := host.Start(ctx, agent.ThreadSpec{})
		if startErr != nil {
			t.Fatal(startErr)
		}
		if appendErr := started.Append(ctx, event.TurnStarted{TurnID: "turn-1"}); appendErr != nil {
			t.Fatal(appendErr)
		}
		_, state, recordsErr := started.Records()
		if recordsErr != nil {
			t.Fatal(recordsErr)
		}
		*slot.thread = started
		*slot.id = state.SessionID
	}
	svc, err := NewPostbox(ctx, PostboxOptions{Host: host, Sessions: true, UserID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	fx.svc = svc
	return fx
}

func bindSender(t *testing.T, svc *Postbox, threadID string) *PostboxSender {
	t.Helper()
	sender, err := svc.Bind(context.Background(), threadID, "turn-1")
	if err != nil {
		t.Fatalf("bind %s: %v", threadID, err)
	}
	return sender
}

func (fx *postFixture) newThread(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	created, createErr := fx.host.Start(ctx, agent.ThreadSpec{})
	if createErr != nil {
		t.Fatal(createErr)
	}
	if appendErr := created.Append(ctx, event.TurnStarted{TurnID: "turn-1"}); appendErr != nil {
		t.Fatal(appendErr)
	}
	_, state, recordsErr := created.Records()
	if recordsErr != nil {
		t.Fatal(recordsErr)
	}
	return state.SessionID
}

func mustPost(t *testing.T, sender *PostboxSender, opID, to, text string) PostboxReceipt {
	t.Helper()
	receipt, err := sender.Post(context.Background(), PostboxRequest{OperationID: opID, To: to, Text: text})
	if err != nil {
		t.Fatalf("post to %s: %v", to, err)
	}
	return receipt
}

func TestPostAllSessionPairs(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	out := mustPost(t, bindSender(t, fx.svc, fx.idA), "call-1", fx.idB, "a to b")
	back := mustPost(t, bindSender(t, fx.svc, fx.idB), "call-1", fx.idA, "b to a")
	if out.PairSeq != 1 || back.PairSeq != 1 {
		t.Fatalf("pair seqs = %d, %d; independent pairs must each start at 1", out.PairSeq, back.PairSeq)
	}
	if out.Kind != ReceiptBuffered || out.Delivery != "queued" {
		t.Fatalf("receipt = %+v, want buffered/queued", out)
	}
	snap, err := fx.b.MailSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 1 || snap.Pending[0].Text != "a to b" {
		t.Fatalf("recipient pending = %+v", snap.Pending)
	}
}

func TestPostHostStampsSender(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	receipt := mustPost(t, bindSender(t, fx.svc, fx.idA), "call-9", fx.idB, "stamped")
	compact, err := json.Marshal([3]string{fx.idA, "turn-1", "call-9"})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(compact)
	if want := "mail-" + hex.EncodeToString(sum[:]); receipt.MessageID != want {
		t.Fatalf("message id = %s, want %s", receipt.MessageID, want)
	}
	snap, err := fx.b.MailSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(snap.Pending))
	}
	got := snap.Pending[0]
	if got.From.SessionID != fx.idA || got.From.AgentID != "main" {
		t.Fatalf("from = %+v, want session %s agent main", got.From, fx.idA)
	}
	if got.To.SessionID != fx.idB || got.To.AgentID != "main" {
		t.Fatalf("to = %+v, want session %s agent main", got.To, fx.idB)
	}
}

func TestPostPairOrder(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	sender := bindSender(t, fx.svc, fx.idA)
	for i, op := range []string{"c1", "c2", "c3"} {
		receipt := mustPost(t, sender, op, fx.idB, "msg")
		if receipt.PairSeq != uint64(i+1) {
			t.Fatalf("pair seq = %d, want %d", receipt.PairSeq, i+1)
		}
	}
	snap, err := fx.b.MailSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 3 {
		t.Fatalf("pending = %d, want 3", len(snap.Pending))
	}
	seqs := make([]uint64, 0, 3)
	for _, message := range snap.Pending {
		seqs = append(seqs, message.PairSeq)
	}
	slices.Sort(seqs)
	for i, seq := range seqs {
		if seq != uint64(i+1) {
			t.Fatalf("pair seqs = %v, want 1,2,3 in order", seqs)
		}
	}
}

func (fx *postFixture) assertPostRefusal(t *testing.T, sender *PostboxSender, ctx context.Context, state, fragment string) {
	t.Helper()
	if err := fx.svc.Transition(ctx, fx.idB, state); err != nil {
		t.Fatal(err)
	}
	_, err := sender.Post(ctx, PostboxRequest{OperationID: "op-" + state, To: fx.idB, Text: "hi"})
	if err == nil || !strings.Contains(err.Error(), fragment) || !strings.Contains(err.Error(), fx.idB) {
		t.Fatalf("state %s err = %v, want recipient refusal naming the address", state, err)
	}
	if err := fx.svc.Transition(ctx, fx.idB, StateIdle); err != nil {
		t.Fatal(err)
	}
}

func TestPostReceiptCrashWindows(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()
	sender := bindSender(t, fx.svc, fx.idA)
	for state, fragment := range map[string]string{
		StateCrashed:  "crashed",
		StateFinished: "is finished",
		StateFailed:   "is failed",
		StateArchived: "is archived",
	} {
		fx.assertPostRefusal(t, sender, ctx, state, fragment)
	}
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "op-gone", To: "missing-thread", Text: "hi"}); err == nil ||
		err.Error() != `post: unknown recipient "missing-thread"` {
		t.Fatalf("unknown err = %v", err)
	}
	if err := fx.svc.Transition(ctx, fx.idB, "bogus"); err == nil ||
		err.Error() != `post: invalid endpoint state "bogus"` {
		t.Fatalf("state err = %v", err)
	}
}

func assertPostTextLimit(t *testing.T, sender *PostboxSender, ctx context.Context, to string) {
	t.Helper()
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "big", To: to, Text: strings.Repeat("x", 16385)}); err == nil ||
		err.Error() != "post: text exceeds 16384 bytes" {
		t.Fatalf("long text err = %v", err)
	}
}

func assertPostInvalidAddresses(t *testing.T, sender *PostboxSender, ctx context.Context) {
	t.Helper()
	for _, to := range []string{"", "has space", "no/such/node!", "g-0/n1", "g-xyz/n1"} {
		if _, err := sender.Post(ctx, PostboxRequest{OperationID: "op", To: to, Text: "hi"}); err == nil ||
			!strings.HasPrefix(err.Error(), "post: invalid address") {
			t.Fatalf("to %q err = %v, want invalid address", to, err)
		}
	}
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "op-absent", To: "UPPER", Text: "hi"}); err == nil ||
		err.Error() != `post: unknown recipient "UPPER"` {
		t.Fatalf("absent id err = %v, want unknown recipient", err)
	}
}

func assertPostSelfShapes(t *testing.T, sender *PostboxSender, ctx context.Context, self, peer string) {
	t.Helper()
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "self", To: self, Text: "hi"}); err == nil ||
		err.Error() != "post: cannot send to self" {
		t.Fatalf("self err = %v", err)
	}
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "self-main", To: "main", Text: "hi"}); err == nil ||
		err.Error() != "post: cannot send to self" {
		t.Fatalf("self main err = %v", err)
	}
	if _, err := sender.Post(ctx, PostboxRequest{OperationID: "blank", To: peer, Text: "   \t\n "}); err == nil ||
		err.Error() != "post: text is empty" {
		t.Fatalf("blank text err = %v", err)
	}
}

func postToRecipient(t *testing.T, sender *PostboxSender, ctx context.Context, rid string, sent int) int {
	t.Helper()
	for range 3 {
		sent++
		op := fmt.Sprintf("agg-%d", sent)
		if sent <= 20 {
			mustPost(t, sender, op, rid, "fill")
			continue
		}
		_, err := sender.Post(ctx, PostboxRequest{OperationID: op, To: rid, Text: "fill"})
		if err == nil || err.Error() != "post: sender rate limit is 20 messages per 60 seconds" {
			t.Fatalf("21st send err = %v, want sender rate (outbox must not trip on settled mail)", err)
		}
	}
	return sent
}

func assertPostSenderAggregate(t *testing.T, fx *postFixture, sender *PostboxSender, ctx context.Context) {
	t.Helper()
	recipients := make([]string, 0, 7)
	for range 7 {
		recipients = append(recipients, fx.newThread(t))
	}
	sent := 0
	for _, rid := range recipients {
		sent = postToRecipient(t, sender, ctx, rid, sent)
	}
}

func postToInbox(t *testing.T, peer *PostboxSender, ctx context.Context, to string, filled int) int {
	t.Helper()
	for range 3 {
		filled++
		op := fmt.Sprintf("inbox-%d", filled)
		if filled <= 20 {
			mustPost(t, peer, op, to, "fill")
			continue
		}
		_, err := peer.Post(ctx, PostboxRequest{OperationID: op, To: to, Text: "fill"})
		if err == nil || err.Error() != "post: recipient mailbox is full (20)" {
			t.Fatalf("full inbox err = %v", err)
		}
	}
	return filled
}

func assertPostInboxFull(t *testing.T, fx *postFixture, ctx context.Context) {
	t.Helper()
	filled := 0
	for range 7 {
		peer := bindSender(t, fx.svc, fx.newThread(t))
		filled = postToInbox(t, peer, ctx, fx.idB, filled)
	}
	snap, err := fx.b.MailSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Pending) != 20 {
		t.Fatalf("pending = %d, want 20", len(snap.Pending))
	}
	for _, disposition := range snap.Dispositions {
		if disposition.Outcome != "pending" {
			t.Fatalf("disposition outcome = %q, want pending", disposition.Outcome)
		}
	}
}

func TestPostBounds(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()
	sender := bindSender(t, fx.svc, fx.idA)
	assertPostTextLimit(t, sender, ctx, fx.idB)
	assertPostInvalidAddresses(t, sender, ctx)
	assertPostSelfShapes(t, sender, ctx, fx.idA, fx.idB)
	assertPostSenderAggregate(t, fx, sender, ctx)
	assertPostInboxFull(t, fx, ctx)
}

func TestPostRejectionSettlesRefused(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()
	var peer *PostboxSender
	for filled := range 20 {
		if filled%3 == 0 {
			peer = bindSender(t, fx.svc, fx.newThread(t))
		}
		mustPost(t, peer, fmt.Sprintf("fill-%d", filled), fx.idB, "fill")
	}
	_, err := peer.Post(ctx, PostboxRequest{OperationID: "overflow", To: fx.idB, Text: "fill"})
	if err == nil || err.Error() != "post: recipient mailbox is full (20)" {
		t.Fatalf("overflow post err = %v", err)
	}
	if refused := countSettled(t, peer, event.MailOutcomeRefused); refused != 1 {
		t.Fatalf("refused settlements = %d, want 1", refused)
	}
	_, err = peer.Post(ctx, PostboxRequest{OperationID: "overflow", To: fx.idB, Text: "fill"})
	if err == nil || !strings.Contains(err.Error(), "post: recipient refused message") {
		t.Fatalf("refused retry err = %v", err)
	}
}

func countSettled(t *testing.T, sender *PostboxSender, outcome string) int {
	t.Helper()
	records, _, err := sender.thread.Records()
	if err != nil {
		t.Fatalf("sender records: %v", err)
	}
	count := 0
	for _, record := range records {
		settled, ok := record.Event.(event.MailSettled)
		if ok && settled.Outcome == outcome {
			count++
		}
	}
	return count
}

func TestPostToolValidatesArgsAtPublicSeam(t *testing.T) {
	fx := testFixture(t)
	ctx := context.Background()
	if got := PostboxTools(ctx, nil); got != nil {
		t.Fatalf("PostboxTools(nil) = %v, want nil", got)
	}
	if got := PostboxTools(ctx, fx.svc); got != nil {
		t.Fatalf("PostboxTools(without thread) = %v, want nil", got)
	}
	tools := PostboxTools(agent.ContextWithThread(ctx, fx.a), fx.svc)
	if len(tools) != 1 || tools[0].Spec().Name != "post" {
		t.Fatalf("PostboxTools = %v, want single post tool", tools)
	}
	post := tools[0]
	assertPostArgRejections(t, ctx, post)
	assertPostArgAcceptances(t, ctx, post)
}

func TestPostToolClosedBoundThreadFailsWithoutDelivery(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	sender, err := fx.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	post := PostboxTools(agent.ContextWithThread(t.Context(), sender), fx.svc)[0]
	var turnCtx context.Context
	err = sender.RunExternalTurn(t.Context(), "send mail", func(ctx context.Context) error {
		turnCtx = ctx
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Close(); err != nil {
		t.Fatal(err)
	}
	bound := context.WithoutCancel(turnCtx)

	call := tool.Call{ID: "closed", Name: "post", Args: jsontext.Value(`{"to":"` + fx.idB + `","text":"not sent"}`)}
	interrupted, cancel := context.WithCancel(bound)
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		want tool.FailureKind
	}{
		{bound, tool.FailureInternal},
		{interrupted, tool.FailureNone},
	} {
		result, runErr := post.Run(tc.ctx, call, tool.Env{})
		if !errors.Is(runErr, agent.ErrClosed) || result.OK || result.Failure != tc.want || len(result.Output) != 0 {
			t.Fatalf("post on closed sender: result=%+v err=%v, want ErrClosed with failure %q and no receipt or refusal", result, runErr, tc.want)
		}
	}
	requirePostboxStatus(t, fx.svc, fx.idB, PostboxStatus{})
}

func assertPostArgRejections(t *testing.T, ctx context.Context, post tool.Tool) {
	t.Helper()
	longTo := strings.Repeat("t", 193)
	longText := strings.Repeat("x", 16385)
	cases := map[string]struct {
		raw  string
		want string
	}{
		"unknown field":   {`{"to":"main","text":"hi","extra":1}`, `post: unknown field "extra"`},
		"missing text":    {`{"to":"main"}`, "post: invalid arguments"},
		"missing to":      {`{"text":"hi"}`, "post: invalid arguments"},
		"non-string text": {`{"to":"main","text":["x"]}`, "post: invalid arguments"},
		"bad reply_to":    {`{"to":"main","text":"hi","reply_to":"nope"}`, "post: invalid arguments"},
		"empty reply_to":  {`{"to":"main","text":"hi","reply_to":""}`, "post: invalid arguments"},
		"long to":         {`{"to":"` + longTo + `","text":"hi"}`, "post: invalid arguments"},
		"long text":       {`{"to":"main","text":"` + longText + `"}`, "post: invalid arguments"},
		"empty text":      {`{"to":"main","text":""}`, "post: invalid arguments"},
		"array":           {`[]`, "post: invalid arguments"},
		"string":          {`"hi"`, "post: invalid arguments"},
		"duplicate":       {`{"to":"a","to":"b","text":"hi"}`, "post: invalid arguments"},
	}
	for name, tc := range cases {
		res, err := post.Run(ctx, tool.Call{ID: "call-" + name, Name: "post", Args: jsontext.Value(tc.raw)}, tool.Env{})
		if err != nil || res.OK || string(res.Output) != tc.want {
			t.Fatalf("%s: res=%+v output=%q err=%v, want OK=false output=%q", name, res, res.Output, err, tc.want)
		}
	}
}

func assertPostArgAcceptances(t *testing.T, ctx context.Context, post tool.Tool) {
	t.Helper()
	validReply := "mail-" + strings.Repeat("a", 64)
	for name, raw := range map[string]string{
		"basic":         `{"to":"main","text":"hi"}`,
		"with reply_to": `{"to":"main","text":"hi","reply_to":"` + validReply + `"}`,
	} {
		res, err := post.Run(ctx, tool.Call{ID: "ok-" + name, Name: "post", Args: jsontext.Value(raw)}, tool.Env{})
		if err != nil || res.OK || string(res.Output) != "post: no mail turn bound" {
			t.Fatalf("%s: res=%+v output=%q err=%v, want arg acceptance reaching mail binding gate", name, res, res.Output, err)
		}
	}
}

func (fx *postFixture) startChildEndpoint(t *testing.T, parentID, runID, agentID string) *agent.Thread {
	t.Helper()
	ctx := context.Background()
	child, err := fx.host.Start(ctx, agent.ThreadSpec{Parent: parentID})
	if err != nil {
		t.Fatalf("start child: %v", err)
	}
	if err := child.Append(ctx, event.TurnStarted{TurnID: "turn-1"}); err != nil {
		t.Fatalf("start child turn: %v", err)
	}
	if err := fx.svc.Register(ctx, PostboxEndpoint{ThreadID: child.ID(), RunID: runID, AgentID: agentID}); err != nil {
		t.Fatalf("register child %s: %v", agentID, err)
	}
	return child
}

func assertMailAddresses(t *testing.T, thread *agent.Thread, wantFrom, wantTo event.MailAddress) {
	t.Helper()
	snap, err := thread.MailSnapshot(context.Background())
	if err != nil {
		t.Fatalf("MailSnapshot: %v", err)
	}
	if len(snap.Pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(snap.Pending))
	}
	got := snap.Pending[0]
	if got.From != wantFrom {
		t.Fatalf("from = %+v, want %+v", got.From, wantFrom)
	}
	if got.To != wantTo {
		t.Fatalf("to = %+v, want %+v", got.To, wantTo)
	}
}

func assertPostUnknownRecipient(t *testing.T, sender *PostboxSender, opID, to string) {
	t.Helper()
	_, err := sender.Post(context.Background(), PostboxRequest{OperationID: opID, To: to, Text: "blocked"})
	want := fmt.Sprintf("post: unknown recipient %q", to)
	if err == nil || err.Error() != want {
		t.Fatalf("post to %q err = %v, want %q", to, err, want)
	}
}

func TestPostboxChildSameRunScopingAndCanonicalAddress(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	peer1 := fx.startChildEndpoint(t, fx.idA, "run-1", "worker-1")
	peer2 := fx.startChildEndpoint(t, fx.idA, "run-1", "worker-2")
	_ = fx.startChildEndpoint(t, fx.idA, "run-2", "worker-3")
	unscoped1 := fx.startChildEndpoint(t, fx.idA, "", "worker-4")
	_ = fx.startChildEndpoint(t, fx.idA, "", "worker-6")
	_ = fx.startChildEndpoint(t, fx.idB, "run-1", "worker-5")

	sender := bindSender(t, fx.svc, peer1.ID())
	mustPost(t, sender, "peer-msg", "worker-2", "hello peer")
	assertMailAddresses(t, peer2,
		event.MailAddress{SessionID: fx.idA, AgentID: peer1.ID()},
		event.MailAddress{SessionID: fx.idA, AgentID: peer2.ID()},
	)

	mustPost(t, sender, "main-msg", "main", "hello main")
	assertMailAddresses(t, fx.a,
		event.MailAddress{SessionID: fx.idA, AgentID: peer1.ID()},
		event.MailAddress{SessionID: fx.idA, AgentID: "main"},
	)

	assertPostUnknownRecipient(t, sender, "cross-run", "worker-3")
	assertPostUnknownRecipient(t, sender, "cross-session", "worker-5")
	assertPostUnknownRecipient(t, sender, "external-root", fx.idB)
	assertPostUnknownRecipient(t, sender, "own-root-raw-id", fx.idA)

	if _, err := sender.Post(context.Background(), PostboxRequest{OperationID: "self-peer", To: "worker-1", Text: "loop"}); err == nil ||
		err.Error() != "post: cannot send to self" {
		t.Fatalf("self peer err = %v, want cannot send to self", err)
	}

	unscopedSender := bindSender(t, fx.svc, unscoped1.ID())
	assertPostUnknownRecipient(t, unscopedSender, "unscoped-to-run", "worker-1")
	assertPostUnknownRecipient(t, unscopedSender, "unscoped-to-unscoped", "worker-6")
	assertPostUnknownRecipient(t, unscopedSender, "unscoped-to-external", fx.idB)
	mustPost(t, unscopedSender, "unscoped-to-main", "main", "from unscoped")
}

func TestPostboxReplyToEnforcesLowerHex(t *testing.T) {
	t.Parallel()
	valid := "mail-" + strings.Repeat("0123456789abcdef", 4)
	if !validReplyTo(valid) {
		t.Fatalf("validReplyTo(%q) = false, want true", valid)
	}
	for _, bad := range []string{
		"mail-" + strings.Repeat("A", 64),
		"mail-" + strings.Repeat("g", 64),
		"mail-" + strings.Repeat("a", 63),
		"mail-" + strings.Repeat("a", 65),
		strings.Repeat("a", 69),
	} {
		if validReplyTo(bad) {
			t.Fatalf("validReplyTo(%q) = true, want false", bad)
		}
	}
	if _, err := parseAddress("g-1/worker"); err == nil || !strings.HasPrefix(err.Error(), "post: invalid address") {
		t.Fatalf("parseAddress(g-1/worker) err = %v, want invalid address", err)
	}
}

func TestPostboxTransitionBeforeRegisterAllowsRunBinding(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()

	peer1, err := fx.host.Start(ctx, agent.ThreadSpec{Parent: fx.idA})
	if err != nil {
		t.Fatalf("start peer1: %v", err)
	}
	if err := peer1.Append(ctx, event.TurnStarted{TurnID: "turn-1"}); err != nil {
		t.Fatalf("start peer1 turn: %v", err)
	}
	if err := fx.svc.Transition(ctx, peer1.ID(), StateRunning); err != nil {
		t.Fatalf("Transition before Register: %v", err)
	}
	if err := fx.svc.Register(ctx, PostboxEndpoint{ThreadID: peer1.ID(), RunID: "run-1", AgentID: "worker-1"}); err != nil {
		t.Fatalf("Register after Transition: %v", err)
	}
	peer2 := fx.startChildEndpoint(t, fx.idA, "run-1", "worker-2")

	mustPost(t, bindSender(t, fx.svc, peer1.ID()), "p1-to-p2", "worker-2", "after transition")
	assertMailAddresses(t, peer2,
		event.MailAddress{SessionID: fx.idA, AgentID: peer1.ID()},
		event.MailAddress{SessionID: fx.idA, AgentID: peer2.ID()},
	)
	mustPost(t, bindSender(t, fx.svc, peer2.ID()), "p2-to-p1", "worker-1", "back to peer1")
	assertMailAddresses(t, peer1,
		event.MailAddress{SessionID: fx.idA, AgentID: peer2.ID()},
		event.MailAddress{SessionID: fx.idA, AgentID: peer1.ID()},
	)
	if err := fx.svc.Register(ctx, PostboxEndpoint{ThreadID: peer1.ID(), RunID: "run-2", AgentID: "worker-1"}); err == nil ||
		err.Error() != "post: endpoint identity conflict" {
		t.Fatalf("conflicting RunID Register err = %v, want endpoint identity conflict", err)
	}
}

func TestPostCloseUnblocksPostAfterRouteExit(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	sender := bindSender(t, fx.svc, fx.idA)
	if err := fx.svc.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	fx.svc.closed.Store(false)
	defer fx.svc.closed.Store(true)
	_, err := sender.Post(context.Background(), PostboxRequest{OperationID: "after-close", To: fx.idB, Text: "hi"})
	if err == nil || err.Error() != "post: service closed" {
		t.Fatalf("post after route exit err = %v, want post: service closed", err)
	}
}

func TestPostCloseWhileWakeBlocksPreservesSettledReceiptAndRejectsQueued(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	inWake := make(chan struct{})
	var wakeOnce sync.Once
	svc, err := NewPostbox(context.Background(), PostboxOptions{
		Host:     fx.host,
		Sessions: true,
		UserID:   "test",
		ContinueForMail: func(ctx context.Context, _ string) error {
			wakeOnce.Do(func() { close(inWake) })
			<-ctx.Done()
			return ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	sender := bindSender(t, svc, fx.idA)

	firstDone := make(chan postResult, 1)
	go func() {
		receipt, postErr := sender.Post(context.Background(), PostboxRequest{OperationID: "in-flight", To: fx.idB, Text: "first"})
		firstDone <- postResult{receipt: receipt, err: postErr}
	}()
	<-inWake

	secondDone := make(chan error, 1)
	go func() {
		_, postErr := sender.Post(context.Background(), PostboxRequest{OperationID: "queued-at-close", To: fx.idB, Text: "second"})
		secondDone <- postErr
	}()

	if err := svc.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	first := <-firstDone
	if first.err != nil || first.receipt.MessageID == "" {
		t.Fatalf("in-flight post = (%+v, %v), want committed receipt", first.receipt, first.err)
	}
	if secondErr := <-secondDone; secondErr == nil || secondErr.Error() != "post: service closed" {
		t.Fatalf("queued post err = %v, want post: service closed", secondErr)
	}
}

func TestPostboxConcurrentRegistryAndDelivery(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	ctx := context.Background()

	unregistered, err := fx.host.Start(ctx, agent.ThreadSpec{Parent: fx.idA})
	if err != nil {
		t.Fatalf("start unregistered child: %v", err)
	}
	if transitionErr := fx.svc.Transition(ctx, unregistered.ID(), StateIdle); transitionErr != nil {
		t.Fatalf("Transition unregistered: %v", transitionErr)
	}

	children := make([]*agent.Thread, 3)
	for i := range children {
		child, startErr := fx.host.Start(ctx, agent.ThreadSpec{Parent: fx.idA})
		if startErr != nil {
			t.Fatalf("start child %d: %v", i, startErr)
		}
		children[i] = child
	}

	sender := bindSender(t, fx.svc, fx.idA)
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if registryErr := fx.cycleRegistry(ctx, children); registryErr != nil {
			errCh <- registryErr
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 3 {
			if _, postErr := sender.Post(ctx, PostboxRequest{
				OperationID: fmt.Sprintf("conc-%d", i),
				To:          fx.idB,
				Text:        "concurrent",
			}); postErr != nil {
				errCh <- postErr
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for runErr := range errCh {
		t.Fatal(runErr)
	}
}

func (fx *postFixture) cycleRegistry(ctx context.Context, children []*agent.Thread) error {
	for i, child := range children {
		ep := PostboxEndpoint{ThreadID: child.ID(), RunID: "run-conc", AgentID: fmt.Sprintf("w-%d", i)}
		if regErr := fx.svc.Register(ctx, ep); regErr != nil {
			return regErr
		}
		if trErr := fx.svc.Transition(ctx, child.ID(), StateFinished); trErr != nil {
			return trErr
		}
		fx.svc.Unregister(child.ID())
	}
	return nil
}

func TestPostPreCancelledContextNotAdmitted(t *testing.T) {
	t.Parallel()
	fx := testFixture(t)
	sender := bindSender(t, fx.svc, fx.idA)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 16 {
		receipt, err := sender.Post(ctx, PostboxRequest{OperationID: fmt.Sprintf("pre-cancelled-%d", i), To: fx.idB, Text: fmt.Sprintf("not admitted %d", i)})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-cancelled post %d err = %v, want context.Canceled", i, err)
		}
		if receipt.MessageID != "" {
			t.Fatalf("pre-cancelled post %d receipt = %+v, want empty MessageID", i, receipt)
		}
	}
	mustPost(t, sender, "pre-cancelled-barrier", fx.idC, "pre-cancelled-barrier")
	snapC, err := fx.c.MailSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapC.Pending) != 1 || snapC.Pending[0].Text != "pre-cancelled-barrier" {
		t.Fatalf("barrier recipient pending = %+v, want exactly the barrier message", snapC.Pending)
	}
	snapB, err := fx.b.MailSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapB.Pending) != 0 {
		t.Fatalf("pre-cancelled posts delivered %d messages", len(snapB.Pending))
	}
}
