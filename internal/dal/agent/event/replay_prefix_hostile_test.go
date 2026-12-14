package event_test

import (
	"encoding/json/jsontext"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func generateThread(r *rand.Rand) []event.Event {
	var events []event.Event
	turns := 1 + r.IntN(5)
	for n := range turns {
		if n > 0 && r.IntN(3) == 0 {
			events = append(events, event.Compaction{FirstKeptSeq: uint64(len(events) + 1), Method: event.CompactionClear})
		}
		events = appendGeneratedTurn(events, r, n, turns)
	}
	return events
}

func appendGeneratedTurn(events []event.Event, r *rand.Rand, n, turns int) []event.Event {
	turn := fmt.Sprintf("t%d", n)
	events = append(events, event.TurnStarted{TurnID: turn})
	if r.IntN(2) == 0 {
		events = append(events, event.TurnEffort{TurnID: turn, Effort: "low"})
	}
	message := generateAssistantMessage(r, turn)
	events = append(events, message)
	last := n == turns-1
	unfinished := false
	for i, call := range message.ToolCalls {
		if last && r.IntN(2) == 0 {
			unfinished = true
			continue
		}
		events = appendCallOutcome(events, r, turn, i, call.ID)
	}
	if !unfinished && (!last || r.IntN(2) == 0) {
		events = append(events, event.TurnCompleted{TurnID: turn, Status: "completed"})
	}
	return events
}

func generateAssistantMessage(r *rand.Rand, turn string) event.AssistantMessage {
	message := event.AssistantMessage{ItemID: turn + "-a", TurnID: turn, StopReason: "stop"}
	for i := range r.IntN(4) {
		message.StopReason = "tool_calls"
		message.ToolCalls = append(message.ToolCalls, event.ToolCall{ID: fmt.Sprintf("%s-c%d", turn, i), Name: "exec", Args: jsontext.Value(`{}`)})
	}
	return message
}

func appendCallOutcome(events []event.Event, r *rand.Rand, turn string, i int, id string) []event.Event {
	switch r.IntN(3) {
	case 0:
		return append(events, event.ToolStarted{CallID: id, TurnID: turn, Tool: "exec", Args: jsontext.Value(`{}`), Class: "exec"},
			event.ToolCompleted{CallID: id, OK: true, Recovered: "none"})
	case 1:
		req := fmt.Sprintf("%s-r%d", turn, i)
		return append(events, event.ApprovalRequested{RequestID: req, CallID: id, Summary: "run"},
			event.ApprovalResolved{RequestID: req, Decision: "decline", By: "user", Reason: "no"},
			event.ToolCompleted{CallID: id, OK: false, Recovered: "none"})
	default:
		return append(events, event.ToolCompleted{CallID: id, OK: false, Recovered: "skipped"})
	}
}

func roundTripGeneratedEvent(t *testing.T, seed uint64, seq int, e event.Event) event.Event {
	t.Helper()
	raw, err := event.Encode(e)
	if err != nil {
		t.Fatalf("seed %d event %d %T: encode: %v", seed, seq, e, err)
	}
	decoded, err := event.Decode(raw)
	if err != nil {
		t.Fatalf("seed %d event %d: decode own encoding %s: %v", seed, seq, raw, err)
	}
	if !reflect.DeepEqual(decoded, e) {
		t.Fatalf("seed %d event %d: round trip changed %+v into %+v", seed, seq, e, decoded)
	}
	return decoded
}

func foldGeneratedEvent(t *testing.T, seed, seq uint64, state event.State, e event.Event) event.State {
	t.Helper()
	next, err := event.Fold(state, seq, e)
	if err != nil {
		t.Fatalf("seed %d: prefix of %d events fails replay: %v", seed, seq, err)
	}
	return next
}

func TestReplayOfEveryPrefixOfGeneratedThreadsSucceeds(t *testing.T) {
	t.Parallel()
	for seed := range uint64(400) {
		state := event.State{}
		for i, e := range generateThread(rand.New(rand.NewPCG(seed, 7))) {
			decoded := roundTripGeneratedEvent(t, seed, i+1, e)
			state = foldGeneratedEvent(t, seed, uint64(i+1), state, decoded)
		}
	}
}

func checkUnfinishedCalls(t *testing.T, seed uint64, seq int, state event.State, unfinished map[string]bool) {
	t.Helper()
	for id := range unfinished {
		_, pending := state.PendingCalls[id]
		_, running := state.InFlight[id]
		if !pending && !running {
			t.Fatalf("seed %d after %d events: unfinished call %s is neither pending nor in flight", seed, seq, id)
		}
	}
}

func TestReplayNeverTurnsAPendingCallIntoAFinishedOne(t *testing.T) {
	t.Parallel()
	for seed := range uint64(400) {
		state := event.State{}
		unfinished := map[string]bool{}
		for i, e := range generateThread(rand.New(rand.NewPCG(seed, 11))) {
			state = foldGeneratedEvent(t, seed, uint64(i+1), state, e)
			switch record := e.(type) {
			case event.AssistantMessage:
				for _, call := range record.ToolCalls {
					unfinished[call.ID] = true
				}
			case event.ToolCompleted:
				delete(unfinished, record.CallID)
			}
			checkUnfinishedCalls(t, seed, i+1, state, unfinished)
		}
	}
}

func checkDeclinedMark(t *testing.T, seed uint64, seq uint64, state event.State, e event.Event) {
	t.Helper()
	if r, ok := e.(event.ApprovalResolved); ok && r.Decision == "decline" && len(state.DeclinedCalls) == 0 {
		t.Fatalf("seed %d seq %d: declined call not recorded", seed, seq)
	}
}

func TestReplayKeepsClearBoundaryAndDeclinedMarksAcrossPrefixes(t *testing.T) {
	t.Parallel()
	for seed := range uint64(400) {
		state := event.State{}
		var wantClear uint64
		for i, e := range generateThread(rand.New(rand.NewPCG(seed, 13))) {
			seq := uint64(i + 1)
			state = foldGeneratedEvent(t, seed, seq, state, e)
			if c, ok := e.(event.Compaction); ok && c.Method == event.CompactionClear {
				wantClear = seq
			}
			if state.ClearedAt != wantClear {
				t.Fatalf("seed %d seq %d: ClearedAt %d, want %d", seed, seq, state.ClearedAt, wantClear)
			}
			checkDeclinedMark(t, seed, seq, state, e)
		}
	}
}

func TestReplayRejectsClearAtWrongSequenceOrDuringTurn(t *testing.T) {
	t.Parallel()
	clear := func(first uint64) event.Compaction {
		return event.Compaction{FirstKeptSeq: first, Method: event.CompactionClear}
	}
	if _, err := foldEvents(t, event.TurnStarted{TurnID: "t"}, clear(2)); err == nil {
		t.Fatal("clear inside a running turn folded")
	}
	if _, err := foldEvents(t, clear(5)); err == nil {
		t.Fatal("clear that does not start at its own sequence folded")
	}
}

func TestDecodeDamagedRecordsNeverPanicOrHalfApply(t *testing.T) {
	t.Parallel()
	seeds := []string{
		`{"type":"compaction","first_kept_seq":1,"method":"clear","tokens_before":0,"tokens_after":0,"future_member":{"a":[1,2]}}`,
		`{"type":"approval.resolved","request_id":"r","decision":"decline","by":"user","reason":"` + strings.Repeat("\u202e", 600) + `"}`,
		`{"type":"approval.resolved","request_id":"r","decision":"decline","by":"user","reason":"\ud800"}`,
		`{"type":"turn.effort","turn_id":"t","effort":"nonsense"}`,
		`{"type":"turn.effort","turn_id":"t"}`,
		`{"type":"turn.started","turn_id":"t","turn_id":"u"}`,
		`{"type":"nonexistent.future","x":1}`,
		`{"type":"compaction","first_kept_seq":-1,"method":"clear"}`,
		`{"type":"compaction","first_kept_seq":18446744073709551616,"method":"clear"}`,
		`{"type":"compaction","first_kept_seq":1,"method":"clear","summary":"x"}`,
		strings.Repeat(`{"type":"x",`, 5000),
		strings.Repeat(`[`, 100000),
		`{"type":"turn.started","turn_id":"` + strings.Repeat("a\u0301", 100000) + `"}`,
		"{\"type\":\"turn.started\",\"turn_id\":\"\xff\xfe\"}",
		"",
		"null",
		`{"type":null}`,
		`{"type":"turn.started","turn_id":"t"} {"type":"turn.started","turn_id":"t"}`,
	}
	for i, raw := range seeds {
		decoded, err := event.Decode([]byte(raw))
		if err != nil {
			continue
		}
		again, err := event.Encode(decoded)
		if err != nil {
			t.Fatalf("seed %d: accepted record does not re-encode: %v", i, err)
		}
		if _, err := event.Decode(again); err != nil {
			t.Fatalf("seed %d: re-encoding of accepted record is rejected: %v", i, err)
		}
		if err := decoded.Validate(); err != nil {
			t.Fatalf("seed %d: accepted record fails Validate: %v", i, err)
		}
	}
}

func FuzzDecodeFoldNeverPanics(f *testing.F) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 8 {
		for _, e := range generateThread(r) {
			if raw, err := event.Encode(e); err == nil {
				f.Add(raw)
			}
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		decoded, err := event.Decode(raw)
		if err != nil {
			return
		}
		again, err := event.Encode(decoded)
		if err != nil {
			t.Fatalf("accepted record does not re-encode: %v", err)
		}
		second, err := event.Decode(again)
		if err != nil || !reflect.DeepEqual(second, decoded) {
			t.Fatalf("re-encoding changed the record: %v", err)
		}
		_, _ = event.Fold(event.State{}, 1, decoded)
	})
}
