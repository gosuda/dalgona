package musecode_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/model/musecode"
)

type streamResult struct {
	text    string
	calls   []model.ToolCall
	stop    string
	failure *model.Error
}

func drainStream(t *testing.T, stream model.Stream) streamResult {
	t.Helper()
	var out streamResult
	for event := range stream.Events() {
		switch value := event.(type) {
		case model.TextDelta:
			out.text += value.Text
		case model.ToolCall:
			out.calls = append(out.calls, value)
		case model.Done:
			out.stop = value.StopReason
		case model.Error:
			out.failure = &value
		}
	}
	return out
}

type capturedTool struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type capturedRequest struct {
	Model      string         `json:"model"`
	Tools      []capturedTool `json:"tools"`
	ToolChoice any            `json:"tool_choice"`
	Input      []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"input"`
}

func newAttestationTestServer(t *testing.T, longToolName string, seen *capturedRequest) *httptest.Server {
	t.Helper()
	attestedDenied := map[string]bool{
		"bash": true, "shell": true, "web_search": true, "web_fetch": true,
		"apply_patch": true, "read_file": true, "update_plan": true,
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, seen); err != nil {
			t.Fatal(err)
		}
		if rejectInvalidTool(w, seen.Tools, attestedDenied) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"_bash\",\"arguments\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"call_id\":\"c2\",\"name\":\"_apply_patch\",\"arguments\":\"{\\\"input\\\":\\\"*** Begin Patch\\\"}\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":2,\"item\":{\"type\":\"function_call\",\"call_id\":\"c3\",\"name\":\""+longToolName+"\",\"arguments\":\"{}\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
}

func rejectInvalidTool(w http.ResponseWriter, tools []capturedTool, denied map[string]bool) bool {
	for _, tool := range tools {
		if tool.Type != "function" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_tool","message":"custom tools are not supported"}}`))
			return true
		}
		if denied[tool.Name] {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"client_attestation_denied","message":"tool denied"}}`))
			return true
		}
		if len(tool.Name) > 64 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"name must be at most 64 characters"}}`))
			return true
		}
	}
	return false
}

func TestAttestationPrefixingNegativeControlAndRoundTrip(t *testing.T) {
	longToolName := strings.Repeat("x", 64)
	var seen capturedRequest
	srv := newAttestationTestServer(t, longToolName, &seen)
	defer srv.Close()

	req := model.Request{
		Model: "muse-spark-1.3",
		Messages: []model.Message{
			{Role: "user", Text: "run"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "prev", Name: "bash", Args: []byte(`{"cmd":"pwd"}`)}}},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "prev", Name: "bash", Output: []byte(`"/"`)}}},
		},
		Tools: []model.Tool{
			{Name: "bash", Parameters: []byte(`{"type":"object"}`)},
			{Name: "apply_patch", Freeform: true},
			{Name: longToolName, Parameters: []byte(`{"type":"object"}`)},
		},
	}

	assertRawOpenAIFailsAttestation(t, srv, req)

	provider := musecode.New(musecode.Config{
		BaseURL: srv.URL,
		APIKey:  func(context.Context) (string, error) { return "test-key", nil },
		Client:  srv.Client(),
		Retry:   model.RetryOptions{StartTimeout: time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	stream, err := provider.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	assertAttestedStreamResult(t, drainStream(t, stream), &seen, req, longToolName)
}

func assertRawOpenAIFailsAttestation(t *testing.T, srv *httptest.Server, req model.Request) {
	t.Helper()
	rawOpenAI := openai.New(openai.Config{
		BaseURL:            srv.URL,
		APIKey:             func(context.Context) (string, error) { return "test-key", nil },
		Client:             srv.Client(),
		DisableCustomTools: true,
		OmitToolChoice:     true,
		Retry:              model.RetryOptions{StartTimeout: time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	rawStream, err := rawOpenAI.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	rawOut := drainStream(t, rawStream)
	if rawOut.failure == nil || rawOut.failure.Status != http.StatusForbidden {
		t.Fatalf("negative control raw openai result = %+v, want HTTP 403 client_attestation_denied", rawOut)
	}
}

func assertAttestedStreamResult(t *testing.T, out streamResult, seen *capturedRequest, req model.Request, longToolName string) {
	t.Helper()
	if out.failure != nil || out.stop != "toolUse" {
		t.Fatalf("musecode result = %+v, failure = %+v", out, out.failure)
	}
	if seen.ToolChoice != nil {
		t.Fatalf("tool_choice = %v, want omitted", seen.ToolChoice)
	}
	assertOutboundAttestedTools(t, seen.Tools, longToolName)
	assertUnprefixedStreamCalls(t, out.calls, req, longToolName)
}

func assertOutboundAttestedTools(t *testing.T, got []capturedTool, longToolName string) {
	t.Helper()
	wantTools := []capturedTool{
		{Type: "function", Name: "_bash"},
		{Type: "function", Name: "_apply_patch"},
		{Type: "function", Name: longToolName},
	}
	if !slices.Equal(got, wantTools) {
		t.Fatalf("outbound tools = %+v, want %+v", got, wantTools)
	}
}

func assertUnprefixedStreamCalls(t *testing.T, calls []model.ToolCall, req model.Request, longToolName string) {
	t.Helper()
	if len(calls) != 3 {
		t.Fatalf("len(calls) = %d, want 3 (%+v)", len(calls), calls)
	}
	if calls[0].Name != "bash" || calls[1].Name != "apply_patch" || !calls[1].Freeform || calls[2].Name != longToolName {
		t.Fatalf("unprefixed calls = %+v", calls)
	}
	if req.Tools[0].Name != "bash" || req.Messages[1].ToolCalls[0].Name != "bash" {
		t.Fatalf("caller request was mutated: tools=%+v msgs=%+v", req.Tools, req.Messages)
	}
}

func TestModelsSeedsCatalogAndImplementsImageSender(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"muse-spark-1.3"},{"id":"muse-ember-1.0"}]}`))
	}))
	defer srv.Close()

	provider := musecode.New(musecode.Config{
		BaseURL:        srv.URL,
		APIKey:         func(context.Context) (string, error) { return "test-key", nil },
		Client:         srv.Client(),
		ContextWindows: map[string]int{"muse-spark-1.3": 500000},
	})
	sender, ok := any(provider).(model.ImageSender)
	if !ok || !sender.SendsImages() {
		t.Fatal("musecode provider must implement model.ImageSender and return true")
	}

	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertSeededModelsCatalog(t, models)
}

func assertSeededModelsCatalog(t *testing.T, models []model.Model) {
	t.Helper()
	byID := make(map[string]model.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
		if m.ToolChoice || !m.Images {
			t.Fatalf("model %s flags ToolChoice=%v Images=%v", m.ID, m.ToolChoice, m.Images)
		}
	}
	wantIDs := []string{
		"muse-spark-1.3", "muse-spark-1.3-contributor",
		"muse-wonder-1.0", "muse-wonder-1.0-contributor",
		"muse-wonder-full-1.0", "muse-wonder-full-1.0-contributor",
		"muse-ember-1.0",
	}
	for _, id := range wantIDs {
		if _, found := byID[id]; !found {
			t.Fatalf("missing seeded model %s in %+v", id, models)
		}
	}
	if byID["muse-spark-1.3"].Context != 500000 || byID["muse-ember-1.0"].MaxOutput != 524288 {
		t.Fatalf("unexpected limits spark=%+v ember=%+v", byID["muse-spark-1.3"], byID["muse-ember-1.0"])
	}
	if !slices.Contains(byID["muse-wonder-full-1.0-contributor"].Efforts, "max") {
		t.Fatalf("wonder full contributor efforts = %v, want max", byID["muse-wonder-full-1.0-contributor"].Efforts)
	}
}

func TestInactiveSubscriptionErrorEnrichment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"subscription_inactive","message":"no active subscription"},"action_url":"https://muse.meta.ai/subscribe"}`))
	}))
	defer srv.Close()

	provider := musecode.New(musecode.Config{
		BaseURL: srv.URL,
		APIKey:  func(context.Context) (string, error) { return "test-key", nil },
		Client:  srv.Client(),
		Retry:   model.RetryOptions{StartTimeout: time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})

	stream, err := provider.Stream(t.Context(), model.Request{Model: "muse-spark-1.3", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	out := drainStream(t, stream)
	if out.failure == nil || out.failure.Status != http.StatusForbidden {
		t.Fatalf("failure = %+v, want 403", out.failure)
	}
	msg := out.failure.Err.Error()
	if !strings.Contains(msg, "https://muse.meta.ai/subscribe") || !strings.Contains(msg, "dal login muse-code") {
		t.Fatalf("enriched stream error = %q, want actionable guidance + action URL", msg)
	}

	if _, modelsErr := provider.Models(t.Context()); modelsErr == nil || !strings.Contains(modelsErr.Error(), "dal login muse-code") {
		t.Fatalf("enriched models error = %v, want actionable guidance", modelsErr)
	}
}
