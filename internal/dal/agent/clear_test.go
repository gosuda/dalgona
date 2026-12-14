package agent

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestClearContextKeepsHistoryButNotProviderInputAcrossRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) { h.cfg.Config.CompactionKeepTokens = 1 })
	h.write("preclear42-file.txt", "preclear42-file-contents")
	h.model.models = append(h.model.models, "gpt-other")
	h.model.push(
		calls(call{id: "r1", name: "read", args: `{"path":"preclear42-file.txt"}`}),
		textWithInput("preclear42-answer", 10_000), text("fresh-answer"), textWithInput("latest-answer", 10_000), text("fresh-summary"),
	)
	thread := h.start()
	if err := thread.Submit(t.Context(), Input{Text: "preclear42-prompt", Model: "openai/gpt-other"}); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	if !strings.Contains(h.model.raw(1), "preclear42-file-contents") {
		t.Fatal("initial request lacked the tool output")
	}
	before := h.events(thread.ID())
	if err := thread.ClearContext(WithOperation(t.Context(), "clear-operation")); err != nil {
		t.Fatal(err)
	}
	assertClearMarker(t, h, thread, before)
	h.submit(thread, "first fresh prompt")
	h.waitIdle(thread)
	if got := userTexts(h.model.request(2)); !slices.Equal(got, []string{"first fresh prompt"}) {
		t.Fatalf("first input after clear = %q", got)
	}
	thread = reopenThread(t, h, thread.ID())
	h.submit(thread, "second fresh prompt")
	h.waitIdle(thread)
	assertFreshConversation(t, h, thread)
}

func assertFreshConversation(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	request := h.model.request(3)
	if request["model"] != "gpt-other" || !slices.Equal(userTexts(request), []string{"first fresh prompt", "second fresh prompt"}) || !strings.Contains(h.model.raw(3), "fresh-answer") {
		t.Fatalf("wrong model or conversation after reopen: %+v", request)
	}
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "after summary")
	h.waitIdle(thread)
	if !strings.Contains(h.model.raw(5), "fresh-summary") {
		t.Fatal("manual compaction lost the new summary")
	}
	for i := 2; i < h.model.count(); i++ {
		if strings.Contains(h.model.raw(i), "preclear42-") {
			t.Fatalf("cleared history returned in request %d: %+v", i, inputItems(h.model.request(i)))
		}
	}
}

func assertClearMarker(t *testing.T, h *harness, thread *Thread, before []event.Seqd) {
	t.Helper()
	after := h.events(thread.ID())
	if len(after) != len(before)+1 || !reflect.DeepEqual(after[:len(before)], before) {
		t.Fatal("clear must append one marker and preserve all earlier events")
	}
	last := after[len(before)]
	marker, ok := last.Event.(event.Compaction)
	want := event.Compaction{Method: "clear", FirstKeptSeq: last.Seq, TokensBefore: marker.TokensBefore, Operation: "clear-operation"}
	if !ok || marker != want || marker.TokensBefore < 10_000 {
		t.Fatalf("clear marker = %+v", last)
	}
	if h.model.count() != 2 {
		t.Fatal("clear contacted the model")
	}
}

func TestClearContextRefusesRunningTurnWithoutChangingHistory(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gate := make(chan struct{})
	defer close(gate)
	h.model.push(response{gate: gate, body: sseText("finished")})
	thread := h.start()
	h.submit(thread, "active prompt")
	h.waitRequests(1)
	before := h.journalBytes(thread.ID())
	if err := thread.ClearContext(t.Context()); !errors.Is(err, ErrThreadRunning) {
		t.Fatalf("clear during turn = %v", err)
	}
	if h.journalBytes(thread.ID()) != before {
		t.Fatal("refused clear changed the journal")
	}
}

func TestClearContextDropsLateAdvisorContinuation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.idleThread("old task")
	before := mustRead(t, thread, 0)
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := thread.Deliver(t.Context(), blocker(DeliveryContinue, before.Head)); err != nil {
		t.Fatal(err)
	}
	if read := mustRead(t, thread, before.Head); !read.Reset || read.Head != before.Head+1 {
		t.Fatalf("late review crossed clear: %+v", read)
	}
}

func TestClearContextRotatesOnlyTheProviderConversation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var mu sync.Mutex
	var sessions []string
	handler := h.model.handler
	h.model.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mu.Lock()
			sessions = append(sessions, FallbackContextOf(r.Context()).SessionID)
			mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	})
	thread := h.idleThread("before clear")
	id := thread.ID()
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := thread.AskSideQuestion(t.Context(), "after clear"); err != nil {
		t.Fatal(err)
	}
	thread = reopenThread(t, h, id)
	h.submit(thread, "after restart")
	h.waitIdle(thread)
	mu.Lock()
	defer mu.Unlock()
	if thread.ID() != id || len(sessions) != 3 || sessions[0] == sessions[1] || sessions[1] == "" || sessions[1] != sessions[2] {
		t.Fatalf("thread %q changed to %q with provider conversations %q", id, thread.ID(), sessions)
	}
}

func TestClearContextPreservesUndeliveredMail(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.idleThread("old conversation")
	mustMailReceive(t, thread, peerMail(recipientAddress(t, thread), "1", 1000, 1, "pending message"))
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	thread = reopenThread(t, h, thread.ID())
	h.submit(thread, "new conversation")
	h.waitIdle(thread)
	requireRenderedOnce(t, h.model.request(1), "pending message", "new conversation")
	if strings.Contains(h.model.raw(1), "old conversation") {
		t.Fatal("delivering pending mail restored the old conversation")
	}
}

func TestClearContextSurvivesRevertAndFork(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.idleThread("old task")
	if err := thread.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "mistaken follow-up")
	h.waitIdle(thread)
	if err := thread.Revert(t.Context(), lastTurn(h.events(thread.ID())).TurnID); err != nil {
		t.Fatal(err)
	}
	fork, err := thread.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, branch := range []*Thread{thread, fork} {
		if got := h.promptTexts(branch, "replacement"); !slices.Equal(got, []string{"replacement"}) {
			t.Fatalf("reverting the first turn after clear brought back %q", got)
		}
	}
}
