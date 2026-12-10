package openai_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
)

func TestDisableCustomToolsKeepsApplyPatchAsFunctionWithoutNamePrefix(t *testing.T) {
	t.Parallel()
	var capturedBody string
	sse := "" +
		"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"apply_patch\"}}\n\n" +
		"data: {\"type\":\"response.function_call_arguments.done\",\"output_index\":0,\"arguments\":\"{\\\"input\\\":\\\"*** Begin Patch\\\\n*** End Patch\\\"}\"}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"apply_patch\",\"arguments\":\"{\\\"input\\\":\\\"*** Begin Patch\\\\n*** End Patch\\\"}\"}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		capturedBody = string(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer server.Close()

	provider := openai.New(openai.Config{
		BaseURL:              server.URL,
		APIKey:               func(context.Context) (string, error) { return "mk-1", nil },
		DisableCustomTools:   true,
		OmitReasoningSummary: true,
	})
	stream, err := provider.Stream(t.Context(), model.Request{
		Model:     "muse-spark-1.3",
		Reasoning: "high",
		Messages:  []model.Message{{Role: "user", Text: "patch file"}},
		Tools:     []model.Tool{{Name: "apply_patch", Description: "Apply patch", Freeform: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	gotCall := collectFirstToolCall(t, stream)
	checkMuseCompatBody(t, capturedBody)
	if !gotCall.Freeform || gotCall.Name != "apply_patch" || !strings.Contains(string(gotCall.Args), "*** Begin Patch") {
		t.Fatalf("decoded freeform call = %+v", gotCall)
	}
}

func collectFirstToolCall(t *testing.T, stream model.Stream) model.ToolCall {
	t.Helper()
	var gotCall model.ToolCall
	for event := range stream.Events() {
		switch e := event.(type) {
		case model.ToolCall:
			gotCall = e
		case model.Error:
			t.Fatalf("unexpected error: %v", e.Err)
		}
	}
	return gotCall
}

func checkMuseCompatBody(t *testing.T, body string) {
	t.Helper()
	for _, forbidden := range []string{`"type":"custom"`, `"tool_choice"`, `"_apply_patch"`, `"summary":"auto"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("request body contained forbidden %s: %s", forbidden, body)
		}
	}
	for _, required := range []string{`"type":"function"`, `"name":"apply_patch"`} {
		if !strings.Contains(body, required) {
			t.Fatalf("request body missing %s: %s", required, body)
		}
	}
}

func TestOmitToolChoiceMarksListedModelsFalse(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"muse-spark-1.3"}]}`)
	}))
	defer server.Close()
	provider := openai.New(openai.Config{
		BaseURL:        server.URL,
		APIKey:         func(context.Context) (string, error) { return "mk-1", nil },
		OmitToolChoice: true,
	})
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ToolChoice {
		t.Fatalf("models = %+v, want ToolChoice=false", models)
	}
}
