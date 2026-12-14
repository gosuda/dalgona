package rpcserver

import (
	json "encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestAutoEffortPreservesConfiguredModeAndResolvedPickAtCut(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	gate := make(chan struct{})
	defer close(gate)
	r.llm.push(llmReply{body: sseText("done"), gate: gate})
	c := r.connect()
	var started rpc.ThreadStartResponse
	c.ok("thread/start", effortStart(r, "openai/gpt-6.1-sol", "auto"), &started)
	c.await("thread/started", nil)
	id := started.Thread.ID
	turnID := startTurn(t, c, id, "classify this")
	note := c.await("dalgona/turn/effort", nil)
	var live rpc.TurnEffortNotification
	if err := json.Unmarshal(note.Params, &live); err != nil {
		t.Fatal(err)
	}
	expect(t, live.Auto && live.Effort == "medium", "live auto effort", live)
	expect(t, live.ThreadID == id && live.TurnID == turnID, "effort target", live)
	var resumed rpc.ThreadResumeResponse
	r.connect().ok("thread/resume", rpc.ThreadResumeParams{ThreadID: id, ExcludeTurns: true}, &resumed)
	expect(t, resumed.ReasoningEffort == "auto" && resumed.TurnEffortAuto, "resumed mode", resumed)
	expect(t, resumed.TurnEffort != nil && *resumed.TurnEffort == live.Effort, "resumed effort", resumed.TurnEffort)
	var snap rpc.HistorySnapshot
	r.connectNative(ServeOptions{}).ok("dalgona/history/open", rpc.ThreadResumeParams{ThreadID: id}, &snap)
	expect(t, snap.ActiveTurnID == turnID, "snapshot turn", snap.ActiveTurnID)
	expect(t, snap.ReasoningEffort == "auto" && snap.TurnEffortAuto, "snapshot mode", snap)
	expect(t, snap.TurnEffort != nil && *snap.TurnEffort == live.Effort, "snapshot effort", snap.TurnEffort)
	c.ok("turn/interrupt", rpc.TurnInterruptParams{ThreadID: id, TurnID: turnID}, nil)
	c.await("turn/completed", nil)
}

func TestAutoEffortThreadRoleAndSettingsWrites(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	recordRequestsListing(t, r, `{"data":[{"id":"gpt-6.1-sol"}]}`)
	c := r.connect()
	var models rpc.ModelListResponse
	c.ok("model/list", map[string]string{}, &models)
	if len(models.Data) == 0 || len(models.Data[0].SupportedReasoningEfforts) == 0 || models.Data[0].SupportedReasoningEfforts[0].ReasoningEffort != "auto" {
		t.Fatalf("model list omits automatic selection: %+v", models.Data)
	}
	c.ok("config/batchWrite", map[string]any{"edits": []any{batchEdit("model", "openai/gpt-6.1-sol"), batchEdit("reasoning", "auto")}}, nil)
	c.ok("config/value/write", map[string]string{"keyPath": "model_reasoning_effort", "value": "auto"}, nil)
	var read rpc.ConfigReadResponse
	c.ok("config/read", map[string]string{}, &read)
	if read.Config.ModelReasoningEffort != "auto" {
		t.Fatalf("config read dropped auto: %+v", read.Config)
	}
	id := startThread(t, r, c, nil)
	var set rpc.RoleSetResult
	c.ok("dalgona/role/set", rpc.RoleSetParams{ThreadID: id, Scope: "thread", Role: "slow", Model: "openai/gpt-6.1-sol"}, &set)
	c.ok("dalgona/role/set", rpc.RoleSetParams{ThreadID: id, Scope: "thread", Role: "slow", Effort: "auto"}, &set)
	if set.Effort != "auto" || set.Model != "openai/gpt-6.1-sol" {
		t.Fatalf("role override lost model or effort: %+v", set)
	}
}

func TestAutoEffortThreadOverrideAppliesToNextTurnOnlyInThatThread(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	ids := make([]string, 2)
	for i := range ids {
		var started rpc.ThreadStartResponse
		c.ok("thread/start", effortStart(r, "openai/gpt-6.1-sol", "low"), &started)
		c.await("thread/started", nil)
		ids[i] = started.Thread.ID
	}
	c.ok("dalgona/role/set", rpc.RoleSetParams{ThreadID: ids[0], Scope: "thread", Role: "default", Effort: "auto"}, nil)
	for i, id := range ids {
		r.llm.push(llmReply{body: sseText("done")})
		startTurn(t, c, id, "task")
		notification := c.await("dalgona/turn/effort", nil)
		var note rpc.TurnEffortNotification
		if err := json.Unmarshal(notification.Params, &note); err != nil {
			t.Fatal(err)
		}
		expect(t, note.Auto == (i == 0), "thread effort mode", note)
		expect(t, note.Effort == []string{"medium", "low"}[i], "effective effort", note)
		c.await("turn/completed", nil)
	}
}
