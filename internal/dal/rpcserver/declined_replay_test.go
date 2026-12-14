package rpcserver

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestThreadReadMasksStoredDeclinedEditPath(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", "fixture-mask-value")
	r := newRig(t, config.ApprovalAsk)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	call := event.ToolCall{ID: "p", Name: "patch", Args: jsontext.Value(`{"path":"fixture-mask-value/a.go"}`)}
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "u"},
		event.AssistantMessage{TurnID: "u", ItemID: "i", StopReason: "tool_use", ToolCalls: []event.ToolCall{call}},
		event.ApprovalRequested{RequestID: "r", CallID: "p", Summary: "edit file", Class: "edit"},
		event.ApprovalResolved{RequestID: "r", Decision: "decline", By: "user", Reason: "declined by user"},
		event.ToolCompleted{CallID: "p", Output: "declined by user", Recovered: "none"},
		event.TurnCompleted{TurnID: "u", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	var read rpc.ThreadReadResponse
	r.connect().ok("thread/read", map[string]any{"threadId": thread.ID(), "includeTurns": true}, &read)
	for _, item := range read.Thread.Turns[0].Items {
		if item.Type != "fileChange" || item.Status != "declined" {
			continue
		}
		if string(item.Arguments) != `{"paths":["{{secret:EDIT_PROBE_TOKEN}}/a.go"]}` {
			t.Fatalf("unmasked declined path in thread/read: %s", item.Arguments)
		}
		return
	}
	t.Fatal("missing declined edit in thread/read")
}
