package zai_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/zai"
)

func TestZAIRoutesGLM5AnthropicAndFlashCoding(t *testing.T) {
	t.Parallel()
	var anthropicHits, codingHits atomic.Int32
	anthropicServer := httptest.NewServer(zaiAnthropicHandler(&anthropicHits))
	defer anthropicServer.Close()
	codingServer := httptest.NewServer(zaiCodingHandler(&codingHits))
	defer codingServer.Close()

	provider := zai.New(zai.Config{
		AnthropicBaseURL: anthropicServer.URL,
		CodingBaseURL:    codingServer.URL,
		APIKey:           func(context.Context) (string, error) { return "key.secret", nil },
	})
	got := [3]string{collectText(t, provider, "glm-5.3"), collectText(t, provider, "glm-5.4"), collectText(t, provider, "glm-5.3-flash")}
	want := [3]string{"from-anthropic", "from-anthropic", "from-coding"}
	if got != want || anthropicHits.Load() != 2 || codingHits.Load() != 1 {
		t.Fatalf("routes = %q hits=(%d,%d)", got, anthropicHits.Load(), codingHits.Load())
	}
	checkZAIModels(t, provider)
}

func zaiAnthropicHandler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/messages" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ""+
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n"+
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"from-anthropic\"}}\n\n"+
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}
}

func zaiCodingHandler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.2"},{"id":"glm-5.4"}]}`)
		case "/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ""+
				"data: {\"choices\":[{\"delta\":{\"content\":\"from-coding\"}}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
				"data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}
}

func checkZAIModels(t *testing.T, provider *zai.Provider) {
	t.Helper()
	listed, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]model.Model, len(listed))
	for _, item := range listed {
		byID[item.ID] = item
	}
	if byID["glm-5.3"].Context != 1000000 || !byID["glm-5.3-flash"].Images || !byID["glm-5.4"].Images || byID["glm-5.2"].MaxOutput != 131072 {
		t.Fatalf("models = %+v", byID)
	}
}

func collectText(t *testing.T, provider *zai.Provider, modelID string) string {
	t.Helper()
	stream, err := provider.Stream(t.Context(), model.Request{
		Model:    modelID,
		Messages: []model.Message{{Role: "user", Text: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for event := range stream.Events() {
		switch e := event.(type) {
		case model.TextDelta:
			text += e.Text
		case model.Error:
			t.Fatalf("stream error for %s: %v", modelID, e.Err)
		}
	}
	return text
}
