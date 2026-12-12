package agent

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLoopGuardThreeStagesAndToolStripWrapup(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.write("a.txt", "hello\n")
	for i := range 5 {
		h.model.push(calls(call{id: fmt.Sprintf("r%d", i+1), name: "read", args: `{"path":"a.txt"}`}))
	}
	h.model.push(
		calls(call{id: "r6", name: "read", args: `{"path":"a.txt"}`}),
		text("wrapping up without tools"),
	)
	thread := h.start()
	sub := thread.Subscribe()
	h.submit(thread, "read repeatedly")
	h.waitIdle(thread)
	warnings := drainWarnings(sub)

	events := h.events(thread.ID())
	outputs := completedOutputs(events)
	for _, id := range []string{"r1", "r2", "r3", "r4"} {
		if !outputs[id].OK {
			t.Fatalf("%s failed unexpectedly: %+v", id, outputs[id])
		}
	}
	if !strings.Contains(outputs["r4"].Output, "[loop-guard warning]") {
		t.Fatalf("stage 1 call r4 lacked warning footer: %q", outputs["r4"].Output)
	}
	if outputs["r5"].OK || outputs["r5"].Output != loopGuardMessage {
		t.Fatalf("stage 2 call r5 = %+v, want block %q", outputs["r5"], loopGuardMessage)
	}
	if outputs["r6"].OK || outputs["r6"].Output != loopFinalMessage {
		t.Fatalf("stage 3 call r6 = %+v, want wrap-up %q", outputs["r6"], loopFinalMessage)
	}
	assertLoopWrapupRecordedAndToolsStripped(t, h, events, warnings)
}

func assertLoopWrapupRecordedAndToolsStripped(t *testing.T, h *harness, events []event.Seqd, warnings []string) {
	t.Helper()
	if countGuardActions(events, event.GuardActionLoopWrapup) != 1 {
		t.Fatalf("guard.action loop_wrapup count = %d, want 1", countGuardActions(events, event.GuardActionLoopWrapup))
	}
	if countType(events, event.TypeUserMessage) != 1 {
		t.Fatalf("wrap-up must not append synthetic user.message: got %d", countType(events, event.TypeUserMessage))
	}
	if end := lastTurn(events); end.Status != statusCompleted {
		t.Fatalf("turn status = %+v, want completed after wrap-up", end)
	}
	lastReq := h.model.request(h.model.count() - 1)
	if tools, hasTools := lastReq["tools"]; hasTools && tools != nil {
		t.Fatalf("wrap-up request still exposed tools: %#v", tools)
	}
	if !hasWarningContaining(warnings, "loop guard") {
		t.Fatalf("expected loop guard warnings, got %v", warnings)
	}
}

func TestLoopGuardPeriodTwoToFourCycles(t *testing.T) {
	t.Parallel()
	for _, period := range []int{2, 3, 4} {
		t.Run(fmt.Sprintf("period-%d", period), func(t *testing.T) {
			t.Parallel()
			ring := buildCycleRing(period)
			cand := makeLoopEntry("exec", jsontext.Value(`{"step":"slot-0"}`), "", false)
			verdict := checkCycle(ring, cand)
			if verdict.stage != loopStageBlock || verdict.rule != "cycle" {
				t.Fatalf("period-%d cycle verdict = %+v, want stage=block rule=cycle", period, verdict)
			}
			if !strings.Contains(verdict.reason, fmt.Sprintf("period-%d", period)) {
				t.Fatalf("period-%d reason = %q", period, verdict.reason)
			}
		})
	}
}

func buildCycleRing(period int) []loopRingEntry {
	ring := make([]loopRingEntry, 0, period*4)
	for range 4 {
		for slot := range period {
			name := "exec"
			if slot%2 == 1 {
				name = "patch"
			}
			args := jsontext.Value(fmt.Sprintf(`{"step":"slot-%d"}`, slot))
			ring = append(ring, makeLoopEntry(name, args, "exec", true))
		}
	}
	return ring
}

func TestLoopGuardDiceBigramSimilarityAndPaginationExemption(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	for i := range 5 {
		cmd := fmt.Sprintf(`{"command":"echo verifying-long-pipeline-step-%d"}`, i)
		h.model.push(calls(call{id: fmt.Sprintf("d%d", i+1), name: "exec", args: cmd}))
	}
	h.model.push(text("changed approach"))
	thread := h.start()
	h.submit(thread, "similar exec calls")
	h.waitIdle(thread)
	outputs := completedOutputs(h.events(thread.ID()))
	for _, id := range []string{"d1", "d2", "d3", "d4"} {
		if !outputs[id].OK {
			t.Fatalf("%s failed unexpectedly: %+v", id, outputs[id])
		}
	}
	if outputs["d5"].OK || !strings.Contains(outputs["d5"].Output, "near-identical") {
		t.Fatalf("d5 = %+v, want Dice similarity block", outputs["d5"])
	}

	ring := make([]loopRingEntry, 0, 5)
	for i := range 4 {
		args := jsontext.Value(fmt.Sprintf(`{"path":"internal/dal/agent/very_long_source_file.go","offset":%d,"limit":100}`, i*100+1))
		ring = append(ring, makeLoopEntry("read", args, "read", true))
	}
	nextPage := makeLoopEntry("read", jsontext.Value(`{"path":"internal/dal/agent/very_long_source_file.go","offset":401,"limit":100}`), "", false)
	if verdict := checkDice(ring, nextPage); verdict.stage != loopStageNone {
		t.Fatalf("forward read pagination tripped Dice guard: %+v", verdict)
	}
}

func TestLoopGuardReadSimilarityRequiresSamePath(t *testing.T) {
	t.Parallel()
	const prefix = "internal/dal/rpc/testdata/dalgona-schema/dalgona.advisor."
	var history loopHistory
	for _, schema := range []string{"reset.params", "reset.result", "set.params", "set.result", "note"} {
		args := jsontext.Value(`{"path":"` + prefix + schema + `.json"}`)
		if verdict := history.evaluate(nil, "read", args); verdict.stage != loopStageNone {
			t.Errorf("first read of %s tripped loop guard: %+v", schema, verdict)
		}
		history.push(makeLoopEntry("read", args, "read", true))
	}
	for i, want := range []loopStage{loopStageNone, loopStageNone, loopStageWarn, loopStageBlock} {
		args := jsontext.Value(fmt.Sprintf(`{"path":"%snote.json","limit":%d}`, prefix, i+1))
		verdict := history.evaluate(nil, "read", args)
		if verdict.stage != want {
			t.Fatalf("reread %s = %+v, want stage %d", args, verdict, want)
		}
		if verdict.stage != loopStageBlock {
			history.push(makeLoopEntry("read", args, "read", true))
		}
	}
}

func TestLoopGuardInterleavedForwardReadPaginationNotCycle(t *testing.T) {
	t.Parallel()
	ring := make([]loopRingEntry, 0, 8)
	for i := range 4 {
		off := i*100 + 1
		a := jsontext.Value(fmt.Sprintf(`{"path":"internal/dal/agent/very_long_source_file_alpha.go","offset":%d,"limit":100}`, off))
		b := jsontext.Value(fmt.Sprintf(`{"path":"internal/dal/agent/very_long_source_file_beta.go","offset":%d,"limit":100}`, off))
		ring = append(ring,
			makeLoopEntry("read", a, "read", true),
			makeLoopEntry("read", b, "read", true),
		)
	}
	nextA := makeLoopEntry("read", jsontext.Value(`{"path":"internal/dal/agent/very_long_source_file_alpha.go","offset":401,"limit":100}`), "", false)
	if verdict := checkCycle(ring, nextA); verdict.stage != loopStageNone {
		t.Fatalf("interleaved forward read pagination tripped cycle guard: %+v", verdict)
	}
}

func TestLoopGuardEditExecOscillationEscalatesToWrapup(t *testing.T) {
	t.Parallel()
	editArgs := jsontext.Value(`{"path":"a.go","old":"x","new":"y"}`)
	execArgs := jsontext.Value(`{"command":"go test ./..."}`)
	path := []event.Seqd{
		{Seq: 1, Event: event.UserMessage{ItemID: "u1", TurnID: "t1", Text: "fix", Kind: "prompt"}},
		{Seq: 2, Event: event.ApprovalResolved{RequestID: "req-1", Decision: "decline", By: "rule:loop-guard", Reason: "cycle"}},
	}
	seq := uint64(3)
	for i := range 4 {
		eID := fmt.Sprintf("p%d", i+1)
		xID := fmt.Sprintf("x%d", i+1)
		path = append(path,
			event.Seqd{Seq: seq, Event: event.ToolStarted{CallID: eID, TurnID: "t1", Tool: "patch", Args: editArgs, Class: "edit"}},
			event.Seqd{Seq: seq + 1, Event: event.ToolCompleted{CallID: eID, OK: true, Output: "ok", Recovered: "none"}},
			event.Seqd{Seq: seq + 2, Event: event.ToolStarted{CallID: xID, TurnID: "t1", Tool: "exec", Args: execArgs, Class: "exec"}},
			event.Seqd{Seq: seq + 3, Event: event.ToolCompleted{CallID: xID, OK: true, Output: "ok", Recovered: "none"}},
		)
		seq += 4
	}
	history, err := rehydrateLoopHistory(path, func(raw jsontext.Value, _ *event.BlobRef) (jsontext.Value, error) {
		return raw, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	verdict := history.evaluate(path, "patch", editArgs)
	if verdict.stage != loopStageWrapup {
		t.Fatalf("oscillation after prior block = %+v, want stage=wrapup", verdict)
	}
}

func TestLoopGuardWrapupTTSRAbortedDoesNotConsumeWrapupTurn(t *testing.T) {
	t.Parallel()
	path := []event.Seqd{
		{Seq: 1, Event: event.UserMessage{ItemID: "u1", TurnID: "t1", Text: "go", Kind: "prompt"}},
		{Seq: 2, Event: event.GuardAction{TurnID: "t1", Kind: event.GuardActionLoopWrapup, Rule: "identical"}},
		{Seq: 3, Event: event.AssistantMessage{ItemID: "a1", TurnID: "t1", Text: "partial", StopReason: ttsrStopReason, ContextSeq: 2}},
		{Seq: 4, Event: event.GuardAction{TurnID: "t1", Kind: event.GuardActionStreamRecovery, Rule: ttsrRuleControlLeak}},
	}
	system, tools, err := applyWrapupRequest(view{records: path}, "base", []model.Tool{{Name: "read"}})
	if err != nil || tools != nil || !strings.Contains(system, loopFinalDirective) {
		t.Fatalf("wrap-up after ttsr_aborted = (%q, %v, %v), want tools=nil and wrapup directive", system, tools, err)
	}
}

func TestLoopGuardBoundedRingCapacitySixtyFour(t *testing.T) {
	t.Parallel()
	var history loopHistory
	for i := range 3 {
		history.push(makeLoopEntry("read", jsontext.Value(`{"path":"old.txt"}`), "read", true))
		_ = i
	}
	for i := range loopRingCap {
		history.push(makeLoopEntry("read", jsontext.Value(fmt.Sprintf(`{"path":"f-%d.txt"}`, i)), "read", true))
	}
	if len(history.ring) != loopRingCap {
		t.Fatalf("ring len = %d, want %d", len(history.ring), loopRingCap)
	}
	cand := makeLoopEntry("read", jsontext.Value(`{"path":"old.txt"}`), "", false)
	if verdict := checkIdentical(history.ring, cand); verdict.stage != loopStageNone {
		t.Fatalf("evicted calls still tripped identical guard: %+v", verdict)
	}
}

func TestLoopGuardWrapupAllowsExactlyOneToolFreeTurnAndSurvivesRecovery(t *testing.T) {
	t.Parallel()
	path := []event.Seqd{
		{Seq: 1, Event: event.UserMessage{ItemID: "u1", TurnID: "t1", Text: "go", Kind: "prompt"}},
		{Seq: 2, Event: event.GuardAction{TurnID: "t1", Kind: event.GuardActionLoopWrapup, Rule: "identical"}},
	}
	system, tools, err := applyWrapupRequest(view{records: path}, "base", []model.Tool{{Name: "read"}})
	if err != nil || tools != nil || !strings.Contains(system, loopFinalDirective) {
		t.Fatalf("first wrap-up request = (%q, %v, %v), want tools=nil and wrapup directive", system, tools, err)
	}
	withAssistant := slices.Concat(path, []event.Seqd{{
		Seq:   3,
		Event: event.AssistantMessage{ItemID: "a1", TurnID: "t1", Text: "done", StopReason: "stop", ContextSeq: 2},
	}})
	if _, _, err = applyWrapupRequest(view{records: withAssistant}, "base", nil); !errors.Is(err, errLoopWrapupExhausted) {
		t.Fatalf("second wrap-up turn err = %v, want errLoopWrapupExhausted", err)
	}
	withNextUser := slices.Concat(withAssistant, []event.Seqd{{
		Seq:   4,
		Event: event.UserMessage{ItemID: "u2", TurnID: "t2", Text: "new prompt", Kind: "prompt"},
	}})
	wantTools := []model.Tool{{Name: "read"}}
	_, restoredTools, err := applyWrapupRequest(view{records: withNextUser}, "base", wantTools)
	if err != nil || len(restoredTools) != 1 {
		t.Fatalf("new user prompt did not restore tools: len=%d err=%v", len(restoredTools), err)
	}
}

func TestLoopGuardNonHumanGuardActionDoesNotResetIdenticalCount(t *testing.T) {
	t.Parallel()
	args := jsontext.Value(`{"path":"a.txt"}`)
	path := []event.Seqd{
		{Seq: 1, Event: event.UserMessage{ItemID: "u1", TurnID: "t1", Text: "go", Kind: "prompt"}},
		{Seq: 2, Event: event.ToolStarted{CallID: "c1", TurnID: "t1", Tool: "read", Args: args, Class: "read"}},
		{Seq: 3, Event: event.ToolCompleted{CallID: "c1", OK: true, Output: "x", Recovered: "none"}},
		{Seq: 4, Event: event.ToolStarted{CallID: "c2", TurnID: "t1", Tool: "read", Args: args, Class: "read"}},
		{Seq: 5, Event: event.ToolCompleted{CallID: "c2", OK: true, Output: "x", Recovered: "none"}},
		{Seq: 6, Event: event.GuardAction{TurnID: "t1", Kind: event.GuardActionStreamRecovery, Rule: ttsrRuleControlLeak}},
		{Seq: 7, Event: event.ToolStarted{CallID: "c3", TurnID: "t1", Tool: "read", Args: args, Class: "read"}},
		{Seq: 8, Event: event.ToolCompleted{CallID: "c3", OK: true, Output: "x", Recovered: "none"}},
		{Seq: 9, Event: event.ToolStarted{CallID: "c4", TurnID: "t1", Tool: "read", Args: args, Class: "read"}},
		{Seq: 10, Event: event.ToolCompleted{CallID: "c4", OK: true, Output: "x", Recovered: "none"}},
	}
	history, err := rehydrateLoopHistory(path, func(raw jsontext.Value, _ *event.BlobRef) (jsontext.Value, error) {
		return raw, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	verdict := history.evaluate(path, "read", args)
	if verdict.stage != loopStageBlock || verdict.reason != loopGuardMessage {
		t.Fatalf("non-human guard.action reset identical count: got %+v", verdict)
	}
}

func TestLoopGuardSharedWithCursorInBand(t *testing.T) {
	t.Parallel()
	replies := make(chan []string, 1)
	h := newHarness(t, withCursor(t, func(c *cursorConn) {
		var got []string
		for i := range 6 {
			got = append(got, c.invoke(uint32(i+1), fmt.Sprintf("r%d", i+1), "read", "path", "a.txt"))
		}
		replies <- got
		c.endTurn("wrapped up")
	}))
	h.write("a.txt", "hello\n")
	thread := h.idleThread("cursor loop")
	got := <-replies
	events := h.events(thread.ID())
	assertCursorLoopStages(t, events, got)
}

func assertCursorLoopStages(t *testing.T, events []event.Seqd, got []string) {
	t.Helper()
	outputs := completedOutputs(events)
	for _, id := range []string{"r1", "r2", "r3", "r4"} {
		if !outputs[id].OK {
			t.Fatalf("cursor %s failed: %+v", id, outputs[id])
		}
	}
	if !strings.Contains(outputs["r4"].Output, "[loop-guard warning]") {
		t.Fatalf("cursor r4 missing Stage 1 warning: %q", outputs["r4"].Output)
	}
	if outputs["r5"].OK || outputs["r5"].Output != loopGuardMessage {
		t.Fatalf("cursor r5 = %+v, want Stage 2 block", outputs["r5"])
	}
	if outputs["r6"].OK || outputs["r6"].Output != loopFinalMessage {
		t.Fatalf("cursor r6 = %+v, want Stage 3 wrap-up", outputs["r6"])
	}
	if countGuardActions(events, event.GuardActionLoopWrapup) != 1 {
		t.Fatalf("cursor Stage 3 missing durable loop_wrapup guard.action (got %v)", got)
	}
}

func countGuardActions(events []event.Seqd, kind string) int {
	count := 0
	for _, item := range events {
		if action, ok := item.Event.(event.GuardAction); ok && action.Kind == kind {
			count++
		}
	}
	return count
}

func drainWarnings(sub <-chan Update) []string {
	var out []string
	for {
		select {
		case item, ok := <-sub:
			if !ok {
				return out
			}
			if item.Kind == UpdateWarning {
				out = append(out, item.Warning)
			}
		default:
			return out
		}
	}
}

func hasWarningContaining(warnings []string, needle string) bool {
	for _, item := range warnings {
		if strings.Contains(item, needle) {
			return true
		}
	}
	return false
}
