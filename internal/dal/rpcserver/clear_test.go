package rpcserver

import (
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestThreadClearKeepsHistoryAndResetsContextUsage(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	threadID := startThread(t, r, c, map[string]any{"approvalPolicy": "untrusted"})
	turnID := startTurn(t, c, threadID, "visible before clear")
	log := readTurn(t, c.collect())
	params := map[string]string{"threadId": threadID}
	cleared := c.call("thread/clear", params)
	if cleared.Error != nil || canonicalJSON(t, cleared.Result) != "{}" {
		t.Fatalf("thread/clear = %s, error %+v, want {}", cleared.Result, cleared.Error)
	}
	var live rpc.ThreadTokenUsageUpdatedNotification
	mustUnmarshal(t, c.await("thread/tokenUsage/updated", nil).Params, &live)
	expect(t, live.ThreadID == threadID && live.TurnID == turnID, "clear usage identity", live)
	estimate := live.TokenUsage.EstimatedContextTokens
	expect(t, estimate != nil && *estimate == 0, "clear context estimate", estimate)
	expect(t, live.TokenUsage.Total.TotalTokens == 27, "provider usage after clear", live.TokenUsage)
	if arrivalIndex(c, func(m message) bool {
		return m.Method == "item/started" && itemOf(t, m).Type == rpc.KindCompaction
	}) >= 0 {
		t.Fatal("thread/clear announced a context compaction")
	}

	reopen(t, r)
	var resumed rpc.ThreadResumeResponse
	r.connect().ok("thread/resume", params, &resumed)
	expect(t, resumed.Thread.ID == threadID, "resumed thread", resumed.Thread.ID)
	expect(t, resumed.ApprovalPolicy == "untrusted", "resumed approval", resumed.ApprovalPolicy)
	expect(t, reflect.DeepEqual(resumed.TokenUsage, &live.TokenUsage), "resumed usage", resumed.TokenUsage)
	turns := resumed.Thread.Turns
	expect(t, len(turns) == 1 && turns[0].ID == turnID, "resumed turns", turns)
	expect(t, reflect.DeepEqual(turns[0].Items, log.completed), "resumed items", turns[0].Items)
	expect(t, r.llm.requests() == 1, "model requests including clear", r.llm.requests())
}

func TestThreadClearReplayKeepsPostClearMessages(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	bodies := recordBodies(t, r)
	c := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	c.ok("turn/start", prompt(threadID, "prior-message"), nil)
	c.awaitEvent("turn/completed", nil)
	cleared := c.effect("thread/clear", threadID, map[string]any{})
	c.ok("turn/start", prompt(threadID, "retained-message"), nil)
	c.awaitEvent("turn/completed", nil)

	second := r.connectNative(ServeOptions{})
	second.ok("thread/clear", map[string]string{"threadId": threadID, rpc.OperationMember: cleared.operationID}, nil)
	second.ok("turn/start", prompt(threadID, "current-message"), nil)
	second.awaitEvent("turn/completed", nil)
	body := bodies.last()
	if strings.Contains(body, "prior-message") || !strings.Contains(body, "retained-message") || !strings.Contains(body, "current-message") {
		t.Fatalf("model context after repeating thread/clear = %s, want only post-clear messages", body)
	}
}
