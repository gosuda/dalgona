package agent

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type batchReadTool struct {
	name    string
	class   tool.Class
	serial  bool
	arrived *sync.WaitGroup
}

func (b batchReadTool) Spec() tool.Spec {
	return tool.Spec{Name: b.name, Description: "test batch read tool", Schema: jsontext.Value(`{"type":"object"}`), Serial: b.serial}
}

func (b batchReadTool) Class() tool.Class { return b.class }

func (b batchReadTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	if b.arrived == nil {
		return tool.Result{Output: []byte("ok " + call.ID), OK: true}, nil
	}
	b.arrived.Done()
	together := make(chan struct{})
	go func() {
		b.arrived.Wait()
		close(together)
	}()
	select {
	case <-together:
		return tool.Result{Output: []byte("together " + call.ID), OK: true}, nil
	case <-time.After(5 * time.Second):
		return tool.Result{Output: []byte("alone " + call.ID)}, nil
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
}

type gatedSteerTool struct {
	name    string
	class   tool.Class
	entered chan string
	release chan struct{}
}

func (g gatedSteerTool) Spec() tool.Spec {
	return tool.Spec{Name: g.name, Description: "gated tool", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (g gatedSteerTool) Class() tool.Class { return g.class }

func (g gatedSteerTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	select {
	case g.entered <- call.ID:
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
	select {
	case <-g.release:
		return tool.Result{Output: []byte("ran " + call.ID), OK: true}, nil
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
}

type hookSteerExt struct {
	baseExtension
	triggerOn string
	onCall    func()
}

func (e hookSteerExt) ToolCall(_ context.Context, call tool.Call) (HookVerdict, error) {
	if call.Name == e.triggerOn && e.onCall != nil {
		e.onCall()
	}
	return HookVerdict{}, nil
}

func TestReadCallsExecuteConcurrentlyInBatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var arrived sync.WaitGroup
		arrived.Add(2)
		h := newHarness(t, func(h *harness) {
			h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
				return []tool.Tool{batchReadTool{name: "read_fast", class: tool.ClassRead, arrived: &arrived}}, nil
			}
		})
		h.model.push(calls(call{id: "r1", name: "read_fast", args: `{}`}, call{id: "r2", name: "read_fast", args: `{}`}), text("done"))
		h.idleThread("read concurrently")
		results := callOutputs(h.model.request(1))
		if results["r1"] != "together r1" || results["r2"] != "together r2" {
			t.Fatalf("read calls did not execute concurrently: %v", results)
		}
	})
}

func TestMutatingAndSerialCallsPreserveSequentialOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before\n")
	h.model.push(
		calls(
			call{id: "r1", name: "read", args: `{"path":"a.txt"}`},
			call{id: "r2", name: "read", args: `{"path":"a.txt"}`},
			call{id: "w1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})},
			call{id: "r3", name: "read", args: `{"path":"a.txt"}`},
		),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "read patch read")
	h.waitIdle(thread)

	events := h.events(thread.ID())
	if startedSeq(t, events, "w1") <= completionSeq(t, events, "r1") || startedSeq(t, events, "w1") <= completionSeq(t, events, "r2") {
		t.Fatalf("mutating edit w1 started before read batch finished")
	}
	if startedSeq(t, events, "r3") <= completionSeq(t, events, "w1") {
		t.Fatalf("post-edit read r3 started before edit w1 completed")
	}
	outputs := completedOutputs(events)
	if !strings.Contains(outputs["r3"].Output, "after") || strings.Contains(outputs["r1"].Output, "after") {
		t.Fatalf("sequential ordering violated: r1=%q r3=%q", outputs["r1"].Output, outputs["r3"].Output)
	}
}

func TestSerialReadToolNeverJoinsReadBatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var arrived sync.WaitGroup
		arrived.Add(2)
		h := newHarness(t, func(h *harness) {
			h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
				return []tool.Tool{
					batchReadTool{name: "read_fast", class: tool.ClassRead, arrived: &arrived},
					batchReadTool{name: "read_serial", class: tool.ClassRead, serial: true, arrived: &arrived},
				}, nil
			}
		})
		h.model.push(calls(call{id: "r1", name: "read_fast", args: `{}`}, call{id: "s1", name: "read_serial", args: `{}`}), text("done"))
		h.idleThread("serial isolation")
		results := callOutputs(h.model.request(1))
		if results["r1"] != "alone r1" || results["s1"] != "together s1" {
			t.Fatalf("serial tool joined read batch: %v", results)
		}
	})
}

func TestMidBatchSteerDeclinesRemainingCallsWithStrictPairing(t *testing.T) {
	t.Parallel()
	entered := make(chan string, 2)
	release := make(chan struct{})
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{
			gatedSteerTool{name: "step_exec", class: tool.ClassExec, entered: entered, release: release},
			batchReadTool{name: "probe_read", class: tool.ClassRead},
		}
	})
	h.write("a.txt", "one\n")
	h.model.push(
		calls(
			call{id: "c1", name: "step_exec", args: `{}`},
			call{id: "c2", name: "probe_read", args: `{}`},
			call{id: "c3", name: "patch", args: patchArgs("a.txt", [2]string{"one", "two"})},
		),
		text("redirected"),
	)
	thread := h.start()
	h.submit(thread, "run multi-call batch")
	if got := <-entered; got != "c1" {
		t.Fatalf("first entered call = %q, want c1", got)
	}
	if err := thread.Submit(t.Context(), Input{Kind: InputSteer, Text: "change plan now"}); err != nil {
		t.Fatalf("submit steer: %v", err)
	}
	close(release)
	h.waitIdle(thread)

	events := h.events(thread.ID())
	verifySteeredOutcomes(t, events)
	verifyPairedOutputsAndSteer(t, h.model.request(1), []string{"c1", "c2", "c3"}, "change plan now")
	if lastTurn(events).Status != statusCompleted {
		t.Fatalf("turn status = %q, want completed after steered continuation", lastTurn(events).Status)
	}
}

func verifySteeredOutcomes(t *testing.T, events []event.Seqd) {
	t.Helper()
	if started(events, "c2") || started(events, "c3") {
		t.Fatal("steered unexecuted calls reached tool.started")
	}
	outputs := completedOutputs(events)
	if !outputs["c1"].OK || outputs["c1"].Output != "ran c1" {
		t.Fatalf("c1 completion = %+v, want OK", outputs["c1"])
	}
	for id, class := range map[string]string{"c2": "read", "c3": "edit"} {
		verifySteeredDecline(t, events, id, class)
	}
}

func verifySteeredDecline(t *testing.T, events []event.Seqd, id, class string) {
	t.Helper()
	done := completedOutputs(events)[id]
	req := callApprovalRequests(events)[id]
	res := resolutions(events)[id]
	if done.OK || done.Recovered != "none" || done.Output != steerDeclineNote {
		t.Fatalf("%s completion = %+v, want declined non-skipped result", id, done)
	}
	if req.Class != class {
		t.Fatalf("%s approval.requested class = %q, want %q", id, req.Class, class)
	}
	if res.Decision != "decline" || res.By != "user" {
		t.Fatalf("%s approval.resolved = %+v, want decline by user", id, res)
	}
}

func callApprovalRequests(events []event.Seqd) map[string]event.ApprovalRequested {
	out := make(map[string]event.ApprovalRequested)
	for _, item := range events {
		if req, ok := item.Event.(event.ApprovalRequested); ok {
			out[req.CallID] = req
		}
	}
	return out
}

func verifyPairedOutputsAndSteer(t *testing.T, request map[string]any, callIDs []string, steerText string) {
	t.Helper()
	items := inputItems(request)
	var seenIDs []string
	lastOutputIdx := -1
	steerIdx := -1
	for idx, item := range items {
		if item["type"] == "function_call_output" {
			id, _ := item["call_id"].(string)
			seenIDs = append(seenIDs, id)
			lastOutputIdx = idx
		}
		if item["role"] == "user" && strings.Contains(textOf(item), steerText) {
			steerIdx = idx
		}
	}
	if !slices.Equal(seenIDs, callIDs) {
		t.Fatalf("paired tool outputs = %v, want %v", seenIDs, callIDs)
	}
	if steerIdx <= lastOutputIdx {
		t.Fatalf("steer index = %d, last output index = %d; steer must follow paired outputs", steerIdx, lastOutputIdx)
	}
}

func TestPrepareBatchMidBatchSteerDeclinesRemaining(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	var steeredOnce sync.Once
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Extension = func(th *Thread) Extension {
			return hookSteerExt{
				triggerOn: "probe_a",
				onCall: func() {
					steeredOnce.Do(func() {
						_ = th.Submit(context.Background(), Input{Kind: InputSteer, Text: "stop batch prepare"})
					})
				},
			}
		}
		h.extraTools = []tool.Tool{
			countedReadTool{name: "probe_a", ran: &ran},
			countedReadTool{name: "probe_b", ran: &ran},
			countedReadTool{name: "probe_c", ran: &ran},
		}
	})
	h.model.push(
		calls(
			call{id: "r1", name: "probe_a", args: `{}`},
			call{id: "r2", name: "probe_b", args: `{}`},
			call{id: "r3", name: "probe_c", args: `{}`},
		),
		text("steered done"),
	)
	thread := h.start()
	h.submit(thread, "batch prepare steer")
	h.waitIdle(thread)

	if got := ran.Load(); got != 1 {
		t.Fatalf("executed read tools = %d, want 1 before mid-batch steer", got)
	}
	events := h.events(thread.ID())
	if started(events, "r2") || started(events, "r3") {
		t.Fatal("r2 or r3 started after mid-prepare steer")
	}
	outputs := completedOutputs(events)
	if !outputs["r1"].OK || outputs["r2"].Output != steerDeclineNote || outputs["r3"].Output != steerDeclineNote {
		t.Fatalf("unexpected outputs: r1=%+v r2=%+v r3=%+v", outputs["r1"], outputs["r2"], outputs["r3"])
	}
	verifyPairedOutputsAndSteer(t, h.model.request(1), []string{"r1", "r2", "r3"}, "stop batch prepare")
}

type countedReadTool struct {
	name string
	ran  *atomic.Int32
}

func (c countedReadTool) Spec() tool.Spec {
	return tool.Spec{Name: c.name, Description: "counted read", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (countedReadTool) Class() tool.Class { return tool.ClassRead }

func (c countedReadTool) Run(_ context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	c.ran.Add(1)
	return tool.Result{Output: []byte("ok " + call.ID), OK: true}, nil
}

func TestDeclineCallCancelledContextAndEmptyCallID(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	if err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "t1"},
		event.UserMessage{ItemID: "u1", TurnID: "t1", Kind: "prompt", Text: "go"},
		event.AssistantMessage{ItemID: "m1", TurnID: "t1", ToolCalls: []event.ToolCall{{ID: "c1", Name: "read", Args: jsontext.Value(`{}`)}}, StopReason: "tool_calls"},
	); err != nil {
		t.Fatal(err)
	}
	tools, err := thread.toolsFor(t.Context(), "openai/gpt-test")
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread, turnID: "t1", settings: Settings{Approval: config.ApprovalAuto}, tools: tools}
	if err := w.declineCall(t.Context(), event.ToolCall{Name: "read"}, "", verdict{}); err == nil {
		t.Fatal("declineCall with empty call ID succeeded")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := w.declineCall(ctx, event.ToolCall{ID: "c1", Name: "read"}, "", verdict{reason: "steered"}); err != nil {
		t.Fatalf("declineCall on cancelled ctx = %v", err)
	}
	req := callApprovalRequests(h.events(thread.ID()))["c1"]
	done := completedOutputs(h.events(thread.ID()))["c1"]
	if req.Class != "read" || done.Output != "steered" || done.Recovered != "none" {
		t.Fatalf("declined call req=%+v done=%+v", req, done)
	}
}
