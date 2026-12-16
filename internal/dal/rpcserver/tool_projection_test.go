package rpcserver

import (
	"encoding/json/jsontext"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestToolProjectionReplaysUnnamedDeclineOnceInOrder(t *testing.T) {
	t.Parallel()
	var records []event.Seqd
	for _, ev := range []event.Event{
		event.TurnStarted{TurnID: "turn"},
		event.ToolStarted{TurnID: "turn", CallID: "run", Class: "script", Tool: "eval", Args: jsontext.Value(`{}`)},
		event.ApprovalRequested{RequestID: "req", CallID: "run/1", Class: "exec", Summary: "run command"},
		event.ApprovalResolved{RequestID: "req", Decision: "decline", By: "user"},
		event.ToolCompleted{CallID: "run/1", Output: "permission denied", Recovered: "none", CompletedAt: blobEpoch},
		event.ToolStarted{TurnID: "turn", CallID: "run/2", Class: "read", Tool: "read", Args: jsontext.Value(`{}`)},
		event.ToolCompleted{CallID: "run/2", OK: true, Recovered: "none"},
		event.ToolCompleted{CallID: "run", OK: true, Recovered: "none"},
		event.TurnCompleted{TurnID: "turn", Status: rpc.StatusCompleted},
	} {
		records = appendRecord(records, ev)
	}
	live := &nestedSink{}
	tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.sink = live
	for _, rec := range records {
		tr.apply(rec.Seq, rec.Event)
	}
	if len(startsOf(live.starts, "run/1")) != 0 {
		t.Fatal("an unnamed declined command was reported as started")
	}
	checkUnnamedDecline(t, live.completes)
	replay := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	items := replay.replayAll(records)[0].Items
	checkUnnamedDecline(t, items)
	if len(items) != 3 || items[0].ID != "run" || items[1].ID != "run/1" || items[2].ID != "run/2" {
		t.Fatalf("replay lost call order: %+v", items)
	}
}

func checkUnnamedDecline(t *testing.T, items []rpc.Item) {
	t.Helper()
	got := startsOf(items, "run/1")
	if len(got) != 1 {
		t.Fatalf("declined nested completion count = %d, want 1", len(got))
	}
	it := got[0]
	if it.Status != rpc.StatusDeclined || it.Output != "permission denied" || it.DurationMs != nil || it.ExitCode != nil {
		t.Fatalf("unstarted command lost the refusal or acquired execution facts: %+v", it)
	}
}

func TestToolProjectionUsesPreparedArgumentsAtEveryNativeCut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		proposed, prepared event.ToolCall
	}{
		{event.ToolCall{ArgsBlob: blobRef("proposal")}, event.ToolCall{Args: jsontext.Value(`{"path":"prepared"}`)}},
		{event.ToolCall{Args: jsontext.Value(`{"path":"proposal"}`)}, event.ToolCall{ArgsBlob: blobRef("prepared")}},
	} {
		tc.proposed.ID, tc.proposed.Name = "id", "read"
		records := []event.Seqd{
			{Seq: 1, Event: event.TurnStarted{TurnID: "turn"}},
			{Seq: 2, Event: event.AssistantMessage{TurnID: "turn", ToolCalls: []event.ToolCall{tc.proposed}}},
			{Seq: 3, Event: event.ApprovalRequested{RequestID: "req", CallID: "id", Class: "read"}},
			{Seq: 4, Event: event.ApprovalResolved{RequestID: "req", Decision: "accept"}},
			{Seq: 5, Event: event.ToolStarted{TurnID: "turn", CallID: "id", Tool: "read", Class: "read", Args: tc.prepared.Args, ArgsBlob: tc.prepared.ArgsBlob}},
			{Seq: 6, Event: event.ToolCompleted{CallID: "id", OK: true}},
		}
		for _, cut := range []int{5, 6} {
			tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
			tr.deferred = true
			turns, refs := tr.collectSourced(records[:cut])
			items := turns[0].Items
			if len(items) != 1 || string(items[0].Arguments) != string(tc.prepared.Args) {
				t.Fatalf("cut %d: expected prepared arguments %s, got %+v", cut, tc.prepared.Args, items)
			}
			got, want := refs["id"][fieldArguments], tc.prepared.ArgsBlob
			if (got == nil) != (want == nil) || got != nil && *got != *want {
				t.Fatalf("cut %d: got argument blob %v, want %v", cut, got, want)
			}
		}
	}
}

const privateAskMarker = "private-marker"

func requirePrivateAsk(t *testing.T, items []rpc.Item) {
	t.Helper()
	if len(items) != 1 || items[0].Tool != "ask" {
		t.Fatalf("lost private call identity: %+v", items)
	}
	raw, err := rpc.Marshal(items[0])
	if err != nil || strings.Contains(string(raw), privateAskMarker) || items[0].Spill != nil {
		t.Fatalf("generic ask projection contains private detail: %s (%v)", raw, err)
	}
}

func TestToolProjectionNeverDisclosesPrivateAskPayloads(t *testing.T) {
	t.Parallel()
	store := &argsStore{data: map[string]string{"question": `{"questions":["private-marker"]}`}}
	records := []event.Seqd{
		{Seq: 1, Event: event.TurnStarted{TurnID: "turn"}},
		{Seq: 2, Event: event.AssistantMessage{TurnID: "turn", ToolCalls: []event.ToolCall{{ID: "q", Name: "ask", ArgsBlob: blobRef("question")}}}},
		{Seq: 3, Event: event.ApprovalRequested{RequestID: "req", CallID: "q", Class: "read"}},
		{Seq: 4, Event: event.ApprovalResolved{RequestID: "req", Decision: "accept"}},
		{Seq: 5, Event: event.ToolStarted{TurnID: "turn", CallID: "q", Tool: "ask", Class: "read", Args: jsontext.Value(store.data["question"])}},
		{Seq: 6, Event: event.ToolCompleted{CallID: "q", OK: true, Output: privateAskMarker, Spill: &event.Spill{Path: privateAskMarker, Bytes: 20}, Recovered: "none"}},
	}
	live := &nestedSink{}
	tr := newTracker("thread", store.load, nil, nil, slog.New(slog.DiscardHandler))
	tr.sink = live
	for _, rec := range records {
		tr.apply(rec.Seq, rec.Event)
	}
	replay := newTracker("thread", store.load, nil, nil, slog.New(slog.DiscardHandler))
	replay.deferred = true
	turns, refs := replay.collectSourced(records)
	for _, items := range [][]rpc.Item{live.starts, live.completes, turns[0].Items} {
		requirePrivateAsk(t, items)
	}
	if len(refs["q"]) != 0 || len(store.loaded) != 0 {
		t.Fatal("generic disclosure retained or loaded a private argument blob")
	}
}

func requireExecutionFailure(t *testing.T, done rpc.Item) {
	t.Helper()
	if done.Status != rpc.StatusFailed || done.Output != "first failure\nlast line" || done.ExitCode == nil || *done.ExitCode != 7 {
		t.Fatalf("failure did not retain the journaled result: %+v", done)
	}
	if done.DurationMs == nil || *done.DurationMs != 50 {
		t.Fatalf("execution duration included approval time: %v", done.DurationMs)
	}
}

func TestToolProjectionDoesNotStreamApprovalOrLateOutput(t *testing.T) {
	t.Parallel()
	args := jsontext.Value(`{"command":"check"}`)
	prefix := []event.Seqd{
		{Seq: 1, Event: event.TurnStarted{TurnID: "turn", StartedAt: blobEpoch}},
		{Seq: 2, Event: event.AssistantMessage{TurnID: "turn", ToolCalls: []event.ToolCall{{ID: "c", Name: "exec", Args: args}}}},
		{Seq: 3, Event: event.ApprovalRequested{RequestID: "req", CallID: "c", Class: "exec"}},
	}
	tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.replayLive(prefix)
	s := &nestedSink{}
	tr.sink = s
	tr.execOutput("c", "before approval")
	tr.apply(4, event.ApprovalResolved{RequestID: "req", Decision: "accept"})
	tr.execOutput("c", "before start")
	start := blobEpoch.Add(time.Minute)
	tr.apply(5, event.ToolStarted{TurnID: "turn", CallID: "c", Tool: "exec", Class: "exec", Args: args, StartedAt: start})
	tr.execOutput("c", "partial")
	tr.apply(6, event.ToolCompleted{CallID: "c", Output: "first failure\nlast line", ExitCode: new(7), CompletedAt: start.Add(50 * time.Millisecond)})
	tr.execOutput("c", "after completion")
	if len(s.starts) != 0 || len(s.completes) != 1 {
		t.Fatalf("resumed approval emitted %d additional starts and %d completions", len(s.starts), len(s.completes))
	}
	requireExecutionFailure(t, s.completes[0])
	first := slices.Index(s.notes, outputDeltaMethod)
	if first < 0 || slices.Index(s.notes[first+1:], outputDeltaMethod) != -1 {
		t.Fatalf("expected one in-execution delta, notes: %v", s.notes)
	}
}

func TestToolProjectionIgnoresRepeatedCompletionButNotReusedID(t *testing.T) {
	t.Parallel()
	s := &nestedSink{}
	tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.sink = s
	var seq uint64
	for _, turn := range []string{"first", "second"} {
		tr.apply(seq+1, event.TurnStarted{TurnID: turn})
		done := event.ToolCompleted{CallID: "c", OK: true, Output: turn}
		if turn == "second" {
			tr.apply(seq+2, event.AssistantMessage{TurnID: turn, ToolCalls: []event.ToolCall{{ID: "c", Name: "read", Args: jsontext.Value(`{}`)}}})
			done.OK, done.Recovered = false, "skipped"
		} else {
			tr.apply(seq+2, event.ToolStarted{TurnID: turn, CallID: "c", Tool: "read", Class: "read", Args: jsontext.Value(`{}`)})
		}
		tr.apply(seq+3, done)
		tr.apply(seq+3, done)
		tr.apply(seq+4, done)
		tr.apply(seq+5, event.TurnCompleted{TurnID: turn, Status: rpc.StatusCompleted})
		seq += 5
	}
	if len(s.completes) != 2 || s.completes[0].Output != "first" || s.completes[1].Output != "second" {
		t.Fatalf("expected one result per turn, got %+v", s.completes)
	}
}

func TestToolProjectionDoesNotTurnRunningInterruptionIntoDecline(t *testing.T) {
	t.Parallel()
	s := &nestedSink{}
	tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
	tr.sink = s
	tr.apply(1, event.TurnStarted{TurnID: "turn"})
	tr.apply(2, event.ToolStarted{TurnID: "turn", CallID: "c", Tool: "exec", Class: "exec", Args: jsontext.Value(`{"command":"check"}`)})
	tr.apply(3, event.ApprovalRequested{RequestID: "grant", CallID: "c", Class: "exec"})
	tr.apply(4, event.ApprovalResolved{RequestID: "grant", Decision: "cancel"})
	tr.apply(5, event.ToolCompleted{CallID: "c", Recovered: "interrupted", Output: "interrupted", CompletedAt: blobEpoch})
	if len(s.completes) != 1 || s.completes[0].Status != rpc.StatusFailed || s.completes[0].DurationMs != nil {
		t.Fatalf("already started command interrupted without start time: %+v", s.completes)
	}
}

func TestToolProjectionMasksDisplayedCommandAndDirectory(t *testing.T) {
	t.Parallel()
	probe := "AKIA" + strings.Repeat("Z", 16)
	started := event.ToolStarted{
		CallID: "c1", TurnID: "turn-1", Tool: "exec", Class: "exec",
		Command: "check " + probe, Cwd: "/project/" + probe,
		Args: jsontext.Value(`{"command":"check ` + probe + `","cwd":"/project/` + probe + `"}`),
	}
	for _, deferred := range []bool{false, true} {
		it, _ := commandItem(t, &argsStore{}, deferred, started)
		if !strings.HasPrefix(it.Command, "check ") || !strings.HasPrefix(it.Cwd, "/project/") {
			t.Fatal("masking removed non-sensitive command or directory text")
		}
		if strings.Contains(it.Command, probe) || strings.Contains(it.Cwd, probe) {
			t.Fatalf("deferred=%v exposed a recognized pattern in a command or directory", deferred)
		}
	}
}

func TestToolProjectionWritesMaskedOutputAcrossEveryByteSplit(t *testing.T) {
	t.Parallel()
	const output = "{{secret:EXAMPLE}}\r\n\x1b[31m한𝄞\x1b[0m\n`<b>$x$`"
	for cut := 0; cut <= len(output); cut++ {
		s := &planSink{}
		tr := newPlanTracker(s)
		tr.apply(1, event.TurnStarted{TurnID: "turn"})
		tr.apply(2, event.ToolStarted{TurnID: "turn", CallID: "c", Tool: "exec", Class: "exec", Args: jsontext.Value(`{"command":"test"}`)})
		tr.execOutput("c", output[:cut])
		tr.execOutput("c", output[cut:])
		var joined strings.Builder
		for i, method := range s.methods {
			if method != outputDeltaMethod {
				continue
			}
			raw, err := rpc.Marshal(s.notes[i]())
			if err != nil {
				t.Fatalf("split %d produced an invalid delta: %v", cut, err)
			}
			var note rpc.CommandExecutionOutputDeltaNotification
			mustUnmarshal(t, raw, &note)
			joined.WriteString(note.Delta)
		}
		if joined.String() != output {
			t.Fatalf("split %d changed already masked output to %q", cut, joined.String())
		}
	}
}
