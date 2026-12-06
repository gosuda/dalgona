package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func boundedThread(t *testing.T, what string, raw jsontext.Value) string {
	t.Helper()
	var body struct {
		Thread struct {
			ID           string         `json:"id"`
			ForkedFromID string         `json:"forkedFromId"`
			Turns        jsontext.Value `json:"turns"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", what, err)
	}
	if string(body.Thread.Turns) != "[]" {
		t.Fatalf("%s turns = %s, want []", what, body.Thread.Turns)
	}
	return body.Thread.ForkedFromID
}

func TestNativeForkOfACompletedTurnCarriesNoTurns(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	r.llm.push(llmReply{body: sseText("answer")})
	c.ok("turn/start", prompt(threadID, "question"), nil)
	c.awaitEvent("turn/completed", nil)
	m := c.call("thread/fork", map[string]any{"threadId": threadID})
	if m.Error != nil {
		t.Fatalf("thread/fork failed: %d %s", m.Error.Code, m.Error.Message)
	}
	if from := boundedThread(t, "thread/fork response", m.Result); from != threadID {
		t.Fatalf("fork names %q as its source, want %q", from, threadID)
	}
	started := c.awaitEvent("thread/started", func(event rpc.Event) bool {
		var params struct {
			Thread struct {
				ForkedFromID string `json:"forkedFromId"`
			} `json:"thread"`
		}
		return json.Unmarshal(event.Params, &params) == nil && params.Thread.ForkedFromID == threadID
	})
	boundedThread(t, "thread/started of the fork", started.Params)
}
