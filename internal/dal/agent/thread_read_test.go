package agent

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func readBuiltin(t *testing.T, th *Thread, name, args string) string {
	t.Helper()
	for _, builtin := range th.registerBuiltinTools(nil) {
		if builtin.Spec().Name != name || builtin.Class() != tool.ClassRead {
			continue
		}
		result, err := builtin.Run(t.Context(), tool.Call{Args: jsontext.Value(args)}, tool.Env{})
		if err != nil {
			return err.Error()
		}
		return string(result.Output)
	}
	t.Fatalf("missing read builtin %s", name)
	return ""
}

func transcriptTurns(t *testing.T, h *harness, th *Thread) {
	t.Helper()
	h.model.push(text("first"), textWithInput("last", 10000))
	for _, prompt := range []string{"dropped-prompt", "kept-prompt"} {
		h.submit(th, prompt)
		h.waitIdle(th)
	}
}

func transcriptHarness(t *testing.T) *harness {
	t.Helper()
	return newHarness(t, func(h *harness) { h.cfg.Config.CompactionKeepTokens = 1 })
}

func summarizedTranscript(t *testing.T, h *harness, th *Thread) uint64 {
	t.Helper()
	transcriptTurns(t, h, th)
	h.model.push(text("brief"))
	if err := th.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, item := range h.events(th.ID()) {
		if marker, ok := item.Event.(event.Compaction); ok && marker.Method != event.CompactionClear {
			if marker.Summary != "brief" {
				t.Fatalf("stored summary %q", marker.Summary)
			}
			return marker.FirstKeptSeq
		}
	}
	t.Fatal("missing marker")
	return 0
}

func TestThreadReadRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
	th := newHarness(t).start()
	for _, raw := range []string{
		``, `null`, `[]`, `true`, `{"id":`, `{} {}`, `{} x`,
		`{"unknown":1}`, `{"ID":"other"}`, `{"limit":256,"lim\u0069t":512}`,
		`{"id":null}`, `{"id":7}`, `{"from_seq":null}`, `{"to_seq":null}`, `{"limit":null}`,
		`{"from_seq":"1"}`, `{"to_seq":false}`, `{"limit":"256"}`,
		`{"from_seq":-1}`, `{"to_seq":1.5}`, `{"limit":256.5}`,
		`{"from_seq":18446744073709551616}`, `{"to_seq":18446744073709551616}`,
		`{"limit":18446744073709551872}`,
	} {
		got := readBuiltin(t, th, "thread_read", raw)
		if !strings.HasPrefix(got, "thread_read: invalid arguments:") {
			t.Errorf("expected argument rejection for %q, got %q", raw, got)
		}
	}
}

func TestThreadReadDefaultsAndRangeBounds(t *testing.T) {
	t.Parallel()
	h := transcriptHarness(t)
	th := h.start()
	summarizedTranscript(t, h, th)
	for _, raw := range []string{
		`{}`, `{"limit":256}`, ` {"to_seq":18446744073709551615,"from_seq":0,"limit":32768} `,
	} {
		if got := readBuiltin(t, th, "thread_read", raw); !strings.Contains(got, "dropped-prompt") {
			t.Errorf("expected earlier prompt for %s, got %q", raw, got)
		}
	}
	for _, raw := range []string{`{"to_seq":0}`, `{"from_seq":18446744073709551615}`} {
		if got := readBuiltin(t, th, "thread_read", raw); got != "" {
			t.Errorf("expected empty range for %s, got %q", raw, got)
		}
	}
	for _, raw := range []string{
		`{"limit":255}`, `{"limit":32769}`, `{"from_seq":18446744073709551615,"to_seq":18446744073709551614}`,
	} {
		if got := readBuiltin(t, th, "thread_read", raw); !strings.HasPrefix(got, "thread_read: ") {
			t.Errorf("expected range rejection for %s, got %q", raw, got)
		}
	}
}

func TestThreadReadDefaultLimitOnSingleEvent(t *testing.T) {
	t.Parallel()
	root := newHarness(t).start()
	child := transcriptChild(t, root)
	body := strings.Repeat("word ", 7000) + "end"
	appendTranscript(t, child, event.TurnStarted{TurnID: "long"},
		event.UserMessage{TurnID: "long", ItemID: "long", Kind: "prompt", Text: body},
		event.UserMessage{TurnID: "long", ItemID: "next", Kind: "steer", Text: "later"})
	status, err := child.Status()
	if err != nil {
		t.Fatal(err)
	}
	seq := status.Head - 1
	args := fmt.Sprintf(`{"id":%q,"from_seq":%d,"to_seq":%d`, child.ID(), seq, seq)
	got := readBuiltin(t, root, "thread_read", args+`}`)
	if !strings.Contains(got, "[truncated]") || got != readBuiltin(t, root, "thread_read", args+`,"limit":8192}`) {
		t.Errorf("expected the default 8192-token page, got %d bytes", len(got))
	}
	full := readBuiltin(t, root, "thread_read", args+`,"limit":32768}`)
	if !strings.Contains(full, body) || strings.Contains(full, "private-") || strings.Contains(full, "later") {
		t.Errorf("expected only the complete event at seq %d, got %d bytes", seq, len(full))
	}
}

func TestThreadReadExcludesClearedConversation(t *testing.T) {
	t.Parallel()
	h := transcriptHarness(t)
	th := h.start()
	h.model.push(text("old"))
	h.submit(th, "forgotten-prompt")
	h.waitIdle(th)
	if err := th.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	summarizedTranscript(t, h, th)
	got := readBuiltin(t, th, "thread_read", `{"from_seq":1}`)
	if strings.Contains(got, "forgotten-prompt") || !strings.Contains(got, "dropped-prompt") {
		t.Fatal(got)
	}
}

func TestThreadReadSelfOnlyDroppedSpan(t *testing.T) {
	t.Parallel()
	h := transcriptHarness(t)
	th := h.start()
	if got := readBuiltin(t, th, "thread_read", `{}`); got != "thread_read: this thread has no compacted messages" {
		t.Fatal(got)
	}
	first := summarizedTranscript(t, h, th)
	got := readBuiltin(t, th, "thread_read", fmt.Sprintf(`{"id":%q,"to_seq":99999}`, th.ID()))
	if !strings.Contains(got, "dropped-prompt") {
		t.Fatal(got)
	}
	for line := range strings.Lines(got) {
		prefix, _, _ := strings.Cut(line, ": ")
		if seq, err := strconv.ParseUint(prefix, 10, 64); err != nil || seq >= first {
			t.Fatalf("outside dropped range < %d: %q", first, line)
		}
	}
}

func appendTranscript(t *testing.T, th *Thread, items ...event.Event) {
	t.Helper()
	if err := th.Append(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
}

func transcriptChild(t *testing.T, parent *Thread) *Thread {
	t.Helper()
	child, err := parent.host.Start(t.Context(), ThreadSpec{Parent: parent.ID()})
	if err != nil {
		t.Fatal(err)
	}
	id := child.ID()
	appendTranscript(t, parent, event.TurnStarted{TurnID: id},
		event.ToolStarted{CallID: id, TurnID: id, Tool: "task", Args: jsontext.Value(`{}`), Class: "agent"},
		event.ChildSpawned{CallID: id, ChildID: id, Runner: "local"}, event.ToolCompleted{CallID: id, Recovered: "none", OK: true},
		event.TurnCompleted{TurnID: id, Status: "completed"})
	appendTranscript(t, child, event.TurnStarted{TurnID: "seed"},
		event.UserMessage{TurnID: "seed", ItemID: "seed", Kind: "prompt", Text: "private-" + id},
		event.TurnCompleted{TurnID: "seed", Status: "completed"})
	return child
}

func assertTranscriptAccess(t *testing.T, root *Thread, id, want string) {
	t.Helper()
	got := readBuiltin(t, root, "thread_read", fmt.Sprintf(`{"id":%q}`, id))
	if want == "" {
		want = "thread_read: " + id + " is not this thread or one of its subagents"
		if got != want {
			t.Fatalf("want refusal %q, got %q", want, got)
		}
	} else if !strings.Contains(got, want) {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestThreadReadRefusesRewoundAndAdvisorChildren(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.start()
	a := transcriptChild(t, root)
	appendTranscript(t, root, event.Branch{})
	b := transcriptChild(t, root)
	advisor, err := h.host.Start(t.Context(), ThreadSpec{Parent: root.ID(), Advisor: "critic", Overrides: Overrides{Tools: []tool.Tool{}, System: "critic"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID(), advisor.ID(), "unknown"} {
		assertTranscriptAccess(t, root, id, "")
	}
	assertTranscriptAccess(t, root, b.ID(), "private-"+b.ID())
}

func TestThreadReadGrandchildHop(t *testing.T) {
	t.Parallel()
	root := newHarness(t).start()
	child := transcriptChild(t, root)
	grand := transcriptChild(t, child)
	assertTranscriptAccess(t, root, grand.ID(), "private-"+grand.ID())
	appendTranscript(t, child, event.Branch{})
	assertTranscriptAccess(t, root, grand.ID(), "")
}

func TestCompactionReservesPointerSpace(t *testing.T) {
	t.Parallel()
	for _, want := range []error{ErrCompactionSummaryTooLarge, ErrCompactionNotSmaller} {
		h := transcriptHarness(t)
		th := h.start()
		transcriptTurns(t, h, th)
		size := event.MaxInlineBytes - 40
		if errors.Is(want, ErrCompactionNotSmaller) {
			v, err := th.view(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			last := len(v.sizes) - 1
			size = (10000 + v.sizes[last]/4 - 10) * 4
			for _, n := range v.sizes[last-1:] {
				size -= n / 4 * 4
			}
		}
		h.model.push(text(strings.Repeat("x", size)))
		if err := th.Compact(t.Context()); !errors.Is(err, want) || compactionMarkers(h.events(th.ID())) != 0 {
			t.Errorf("want %v without marker, got %v", want, err)
		}
	}
}

func projectedSummary(t *testing.T, th *Thread) string {
	t.Helper()
	v, err := th.view(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	messages, err := th.messages(v)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) == 0 {
		return ""
	}
	return messages[0].Text
}

func TestSummaryPointerDerivedFromMarker(t *testing.T) {
	t.Parallel()
	h := transcriptHarness(t)
	th := h.start()
	first := summarizedTranscript(t, h, th)
	want := fmt.Sprintf("Read earlier messages of this thread with thread_read to_seq %d.", first-1)
	if got := projectedSummary(t, th); !strings.HasSuffix(got, want) {
		t.Errorf("want %q, got %q", want, got)
	}
	child, err := th.Handoff(t.Context(), "continue")
	if err != nil {
		t.Fatal(err)
	}
	if err := th.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, target := range []*Thread{th, child.Thread} {
		if got := projectedSummary(t, target); strings.Contains(got, "thread_read") {
			t.Fatal(got)
		}
	}
}

func TestThreadReadBudgetProperty(t *testing.T) {
	t.Parallel()
	root := newHarness(t).start()
	child := transcriptChild(t, root)
	rng := rand.New(rand.NewPCG(17, 29))
	items := []event.Event{event.TurnStarted{TurnID: "batch"}}
	for i := range 24 {
		id := strconv.Itoa(i)
		items = append(items, event.ToolStarted{CallID: id, TurnID: "batch", Tool: "read", Args: jsontext.Value(`{}`), Class: "read"},
			event.ToolCompleted{CallID: id, Recovered: "none", OK: true, Output: "raw-body" + strings.Repeat("x", rng.IntN(800))},
			event.UserMessage{TurnID: "batch", ItemID: id, Kind: "steer", Text: "batch-msg" + strings.Repeat("m", rng.IntN(250))})
	}
	appendTranscript(t, child, items...)
	for range 30 {
		limit := 256 + rng.IntN(4500)
		got := readBuiltin(t, root, "thread_read", fmt.Sprintf(`{"id":%q,"limit":%d}`, child.ID(), limit))
		checkTranscriptPage(t, got, limit)
	}
}

func checkTranscriptPage(t *testing.T, got string, limit int) {
	t.Helper()
	if len(got) > limit*4 || !strings.Contains(got, "private-") {
		t.Fatalf("limit %d, bytes %d", limit, len(got))
	}
	if strings.Count(got, "batch-msg") < 24 && (strings.Contains(got, "raw-body") || !strings.Contains(got, "next from_seq ")) {
		t.Fatal("lost message before elision or without cursor")
	}
	checkPageOrder(t, got)
}

func checkPageOrder(t *testing.T, got string) {
	t.Helper()
	var last uint64
	for line := range strings.Lines(got) {
		if strings.HasPrefix(line, "next from_seq ") {
			continue
		}
		prefix, _, _ := strings.Cut(line, ": ")
		seq, err := strconv.ParseUint(prefix, 10, 64)
		if err != nil || seq <= last {
			t.Fatalf("invalid order after %d: %q", last, line)
		}
		last = seq
	}
}

func TestThreadReadCitesPrunedBlob(t *testing.T) {
	t.Parallel()
	root := newHarness(t).start()
	child := transcriptChild(t, root)
	body := strings.Repeat("original output\n", 100)
	if _, err := child.PutBlob([]byte(body)); err != nil {
		t.Fatal(err)
	}
	appendTranscript(t, child, event.TurnStarted{TurnID: "prune"},
		event.ToolStarted{CallID: "r", TurnID: "prune", Tool: "read", Args: jsontext.Value(`{}`), Class: "read"},
		event.ToolCompleted{CallID: "r", Recovered: "none", OK: true, Output: body}, event.ContextPruned{TurnID: "prune", CallIDs: []string{"r"}})
	got := readBuiltin(t, root, "thread_read", fmt.Sprintf(`{"id":%q,"limit":256}`, child.ID()))
	_, tail, ok := strings.Cut(got, "recall_block sha256 ")
	sha, _, _ := strings.Cut(tail, "]")
	if !ok || readBuiltin(t, root, "recall_block", fmt.Sprintf(`{"sha256":%q}`, sha)) != body {
		t.Fatalf("unrecoverable output: %q", got)
	}
}

func TestThreadReadMasksSecrets(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	root := newHarness(t, func(h *harness) { h.cfg.Auth = store }).start()
	child := transcriptChild(t, root)
	ref, err := child.PutBlob([]byte("prefix token-abcdefgh1234 suffix"))
	if err != nil {
		t.Fatal(err)
	}
	appendTranscript(t, child, event.TurnStarted{TurnID: "blob"}, event.UserMessage{TurnID: "blob", ItemID: "blob", Kind: "prompt", TextBlob: &ref})
	got := readBuiltin(t, root, "thread_read", fmt.Sprintf(`{"id":%q}`, child.ID()))
	if !strings.Contains(got, "prefix ") || !strings.Contains(got, " suffix") || strings.Contains(got, "token-abcdefgh1234") {
		t.Fatal("blob text missing or unmasked")
	}
}

func TestThreadReadAdvancesPastOversizedLine(t *testing.T) {
	root := newHarness(t).start()
	child := transcriptChild(t, root)
	appendTranscript(t, child, event.TurnStarted{TurnID: "large"},
		event.UserMessage{TurnID: "large", ItemID: "large", Kind: "prompt", Text: "before" + strings.Repeat("雪", 800)},
		event.UserMessage{TurnID: "large", ItemID: "after", Kind: "steer", Text: "after"})
	status, err := child.Status()
	if err != nil {
		t.Fatal(err)
	}
	read := func(from uint64) string {
		return readBuiltin(t, root, "thread_read", fmt.Sprintf(`{"id":%q,"from_seq":%d,"limit":256}`, child.ID(), from))
	}
	got := read(status.Head - 1)
	if len(got) > 1024 || !utf8.ValidString(got) || !strings.Contains(got, "before") || !strings.HasSuffix(got, fmt.Sprintf("[truncated]\nnext from_seq %d", status.Head)) {
		t.Fatalf("page: %q", got)
	}
	if next := read(status.Head); !strings.Contains(next, "after") {
		t.Fatalf("continuation: %q", next)
	}
}
