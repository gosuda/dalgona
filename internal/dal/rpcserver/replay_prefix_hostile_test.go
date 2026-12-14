package rpcserver

import (
	"encoding/json/jsontext"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type hostileCall struct {
	id       string
	declined bool
	ok       bool
	started  int
	finished int
}

func hostileThread(r *rand.Rand) ([]event.Seqd, []*hostileCall) {
	var out []event.Seqd
	var calls []*hostileCall
	add := func(e event.Event) int {
		out = append(out, event.Seqd{Seq: uint64(len(out) + 1), Event: e})
		return len(out)
	}
	turns := 1 + r.IntN(4)
	for n := range turns {
		if n > 0 && r.IntN(3) == 0 {
			add(event.Compaction{FirstKeptSeq: uint64(len(out) + 1), Method: event.CompactionClear})
		}
		turn := fmt.Sprintf("t%d", n)
		add(event.TurnStarted{TurnID: turn})
		var tool []event.ToolCall
		for i := range 1 + r.IntN(3) {
			tool = append(tool, event.ToolCall{ID: fmt.Sprintf("%s-c%d", turn, i), Name: "exec", Args: jsontext.Value(`{"command":"true"}`)})
		}
		msg := event.AssistantMessage{ItemID: turn + "-a", TurnID: turn, StopReason: "tool_calls", ToolCalls: tool}
		add(msg)
		calls = append(calls, hostileTurnCalls(r, msg, n == turns-1, add)...)
	}
	return out, calls
}

func hostileTurnCalls(r *rand.Rand, msg event.AssistantMessage, last bool, add func(event.Event) int) []*hostileCall {
	var calls []*hostileCall
	turn := msg.TurnID
	open := false
	for i, call := range msg.ToolCalls {
		c := &hostileCall{id: call.ID}
		calls = append(calls, c)
		if last && r.IntN(2) == 0 {
			c.started = add(event.ToolStarted{CallID: call.ID, TurnID: turn, Tool: "exec", Args: call.Args, Class: "exec"})
			open = true
			continue
		}
		switch r.IntN(3) {
		case 0:
			c.started = add(event.ToolStarted{CallID: call.ID, TurnID: turn, Tool: "exec", Args: call.Args, Class: "exec"})
			c.ok = true
			c.finished = add(event.ToolCompleted{CallID: call.ID, OK: true, Recovered: "none"})
		case 1:
			req := fmt.Sprintf("%s-r%d", turn, i)
			c.started = add(event.ApprovalRequested{RequestID: req, CallID: call.ID, Summary: "run"})
			add(event.ApprovalResolved{RequestID: req, Decision: "decline", By: "user", Reason: "no"})
			c.declined = true
			c.finished = add(event.ToolCompleted{CallID: call.ID, OK: false, Recovered: "none"})
		default:
			c.finished = add(event.ToolCompleted{CallID: call.ID, OK: false, Recovered: "skipped"})
			c.started = c.finished
		}
	}
	if !open {
		add(event.TurnCompleted{TurnID: turn, Status: "completed"})
	}
	return calls
}

func replayItems(path []event.Seqd) map[string][]string {
	tr := newTracker("t1", nil, nil, nil, slog.New(slog.DiscardHandler))
	items := map[string][]string{}
	for _, turn := range tr.replayAll(path) {
		for _, it := range turn.Items {
			items[it.ID] = append(items[it.ID], it.Status)
		}
	}
	return items
}

func checkReplayPrefix(t *testing.T, seed uint64, path []event.Seqd, calls []*hostileCall) {
	t.Helper()
	n := len(path)
	items := replayItems(path)
	for _, c := range calls {
		var want []string
		switch {
		case c.started > n:
			want = nil
		case c.finished == 0 || c.finished > n:
			want = []string{rpc.StatusInProgress}
		case c.ok:
			want = []string{rpc.StatusCompleted}
		case c.declined:
			want = []string{rpc.StatusDeclined}
		default:
			want = []string{rpc.StatusFailed}
		}
		if got := items[c.id]; !slices.Equal(got, want) {
			t.Fatalf("seed %d prefix %d: call %s replayed as %q, want %q", seed, n, c.id, got, want)
		}
	}
}

func TestReplayOfEveryPrefixNeverRerunsOrMisreportsACall(t *testing.T) {
	t.Parallel()
	for seed := range uint64(300) {
		path, calls := hostileThread(rand.New(rand.NewPCG(seed, 3)))
		for n := 1; n <= len(path); n++ {
			checkReplayPrefix(t, seed, path[:n], calls)
		}
	}
}

func TestReplayOfReorderedAndRepeatedEventsDoesNotPanic(t *testing.T) {
	t.Parallel()
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 5))
		path, _ := hostileThread(r)
		hostile := append([]event.Seqd(nil), path...)
		r.Shuffle(len(hostile), func(i, j int) { hostile[i], hostile[j] = hostile[j], hostile[i] })
		hostile = append(hostile, hostile[:len(hostile)/2]...)
		replayItems(hostile)
		tr := newTracker("t1", nil, nil, nil, slog.New(slog.DiscardHandler))
		tr.replayLive(hostile)
	}
}
