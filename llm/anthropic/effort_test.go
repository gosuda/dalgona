package anthropic

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"testing"

	model "github.com/gosuda/dalgona/llm"
)

func TestClaudeEffortChangePinsTopLevelAndAddsBetaOnlyWithSystemItem(t *testing.T) {
	t.Parallel()
	type capture struct {
		beta         string
		OutputConfig struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
		Messages []jsontext.Value `json:"messages"`
	}
	bodies := make(chan capture, 1)
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := capture{beta: r.Header.Get("anthropic-beta")}
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			t.Error(err)
		}
		bodies <- body
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	req := model.Request{Model: "claude-opus-5-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "first"}}}
	_ = collectStream(t, provider, req)
	first := <-bodies
	if first.beta != "" || first.OutputConfig.Effort != "high" || len(first.Messages) != 1 {
		t.Fatalf("first request: %+v", first)
	}
	req.Messages = append(req.Messages, model.Message{Role: "assistant", Text: "reply"}, model.Message{Role: "user", Text: "second"})
	req.Reasoning = "low"
	req.EffortPlan = model.EffortPlan{Initial: "high", Changes: map[int]string{2: "low"}}
	_ = collectStream(t, provider, req)
	second := <-bodies
	if second.beta != "mid-conversation-output-config-2026-07-01" || second.OutputConfig.Effort != "high" {
		t.Fatalf("second request changed the initial effort or omitted beta: %+v", second)
	}
	if len(second.Messages) != 4 {
		t.Fatalf("expected effort-only system message before second user: %s", second.Messages)
	}
	sameJSON(t, second.Messages[2], `{"role":"system","content":[],"output_config":{"effort":"low"}}`)
}

func TestClaudeEffortUpdatesExcludeUnsupportedRevisions(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"claude-opus-5": true, "claude-opus-5-5": true, "claude-opus-4-8": false,
		"claude-fable-5": false, "claude-fable-5-1": true, "claude-mythos-5-2": true,
		"claude-sonnet-5": false, "claude-sonnet-5-5": true, "claude-haiku-5-5": true,
		"claude-haiku-5-6": false, "claude-haiku-6": false, "glm-5-5": false,
	} {
		if got := supportsPerMessageEffort(id); got != want {
			t.Errorf("%s: cache-safe effort = %v, want %v", id, got, want)
		}
	}
}
