package anthropic_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
)

func TestFallbackContentBlockDropsPreHandoffToolUseAndEmitsHandoff(t *testing.T) {
	t.Parallel()
	sse := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"declined_1\",\"name\":\"exec\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"fallback\",\"from\":{\"model\":\"claude-opus-5-5\"},\"to\":{\"model\":\"claude-sonnet-5-5\"}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"served by fallback\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer server.Close()

	provider := anthropic.New(anthropic.Config{
		BaseURL: server.URL,
		APIKey:  func(context.Context) (string, error) { return "k", nil },
	})
	stream, err := provider.Stream(t.Context(), model.Request{Model: "claude-opus-5-5", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	summary := collectHandoffSummary(stream)
	if summary.err != nil {
		t.Fatalf("unexpected stream error: %v", summary.err)
	}
	if summary.handoff != (model.Handoff{From: "claude-opus-5-5", To: "claude-sonnet-5-5"}) {
		t.Fatalf("handoff = %+v", summary.handoff)
	}
	if summary.toolCalls != 0 || summary.text != "served by fallback" {
		t.Fatalf("summary = %+v", summary)
	}
}

type handoffSummary struct {
	handoff   model.Handoff
	text      string
	toolCalls int
	err       error
}

func collectHandoffSummary(stream model.Stream) handoffSummary {
	var out handoffSummary
	for event := range stream.Events() {
		switch e := event.(type) {
		case model.Handoff:
			out.handoff = e
		case model.TextDelta:
			out.text += e.Text
		case model.ToolCall:
			out.toolCalls++
		case model.Error:
			out.err = e.Err
		}
	}
	return out
}
