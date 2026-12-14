package rpcserver

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestHistoryOpenOmitsResolvedAutoPickAfterInterrupt(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	gate := make(chan struct{})
	defer close(gate)
	r.llm.push(llmReply{body: sseText("done"), gate: gate})
	c := r.connect()
	var started rpc.ThreadStartResponse
	c.ok("thread/start", effortStart(r, "openai/gpt-6.1-sol", "auto"), &started)
	c.await("thread/started", nil)
	id := started.Thread.ID
	turn := startTurn(t, c, id, "classify this")
	c.await("dalgona/turn/effort", nil)
	native := r.connectNative(ServeOptions{})
	params := rpc.ThreadResumeParams{ThreadID: id}
	var active rpc.HistorySnapshot
	native.ok("dalgona/history/open", params, &active)
	if active.ActiveTurnID != turn || !active.TurnEffortAuto || active.TurnEffort == nil {
		t.Fatalf("missing active automatic pick for %s: %+v", turn, active)
	}
	c.ok("turn/interrupt", rpc.TurnInterruptParams{ThreadID: id, TurnID: turn}, nil)
	c.await("turn/completed", nil)
	var idle map[string]jsontext.Value
	native.ok("dalgona/history/open", params, &idle)
	if string(idle["reasoningEffort"]) != `"auto"` {
		t.Fatalf("lost configured mode after interrupt: %s", idle["reasoningEffort"])
	}
	for _, key := range []string{"turnEffort", "turnEffortAuto"} {
		if value, ok := idle[key]; ok {
			t.Errorf("idle history retained %s=%s", key, value)
		}
	}
}
