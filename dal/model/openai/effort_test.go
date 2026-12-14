package openai

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
)

func TestResponsesEffortChangesPreserveRequestLevelAndInputPrefix(t *testing.T) {
	t.Parallel()
	server, capture := requestBodyServer(t)
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	req := model.Request{Model: "gpt-6.3-astra", Reasoning: "low", Messages: []model.Message{{Role: "user", Text: "first"}}}
	send := func() []jsontext.Value {
		t.Helper()
		_ = drainStream(t, provider, req)
		body := capture()
		if body.err != nil {
			t.Fatal(body.err)
		}
		var payload struct {
			Reasoning requestReasoning `json:"reasoning"`
			Input     []jsontext.Value `json:"input"`
		}
		if err := json.Unmarshal(body.body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Reasoning.Effort != "low" {
			t.Fatalf("request-level effort changed: %s", body.body)
		}
		return payload.Input
	}
	first := send()
	req.Messages = append(req.Messages, model.Message{Role: "assistant", Text: "reply"}, model.Message{Role: "user", Text: "second"})
	req.Reasoning = "high"
	req.EffortPlan = model.EffortPlan{Initial: "low", Changes: map[int]string{2: "high"}}
	second := send()
	if len(first) != 1 || len(second) != 4 || string(first[0]) != string(second[0]) {
		t.Fatalf("changed first input or misplaced update: %s, %s", first, second)
	}
	sameJSON(t, second[2], `{"type":"configuration_update","reasoning":{"effort":"high"}}`)
	req.Messages = append(req.Messages, model.Message{Role: "assistant", Text: "next"}, model.Message{Role: "user", Text: "third"})
	req.Reasoning = "low"
	req.EffortPlan.Changes[4] = "low"
	third := send()
	if len(third) != 7 || string(second[2]) != string(third[2]) {
		t.Fatalf("replay lost the previous update: %s", third)
	}
	sameJSON(t, third[5], `{"type":"configuration_update","reasoning":{"effort":"low"}}`)
}

func TestResponsesEffortChangesExcludeProAndOtherGenerations(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"gpt-6.3-astra": true, "gpt-6-luna": true, "gpt-6.1-sol": true,
		"gpt-6-pro": false, "gpt-6.1-sol-pro": false, "gpt-5.6": false,
		"gpt-60": false, "gpt-7": false, "other-6": false,
	} {
		if got := model.SupportsConfigurationUpdate(id); got != want {
			t.Errorf("%s: cache-safe effort = %v, want %v", id, got, want)
		}
	}
	if caps, _ := model.Capabilities("chatgpt", "gpt-6.1-sol"); caps.CacheSafeEffort {
		t.Fatal("ChatGPT sign-in inherited Responses-only effort updates")
	}
}
