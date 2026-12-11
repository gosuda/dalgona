package zai_test

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/internal/dal/model/zai"
)

func TestZAIRoutesGLM5AnthropicAndFlashCoding(t *testing.T) {
	t.Parallel()
	var anthropicHits, codingHits atomic.Int32
	anthropicServer := httptest.NewServer(zaiAnthropicHandler(&anthropicHits, nil))
	defer anthropicServer.Close()
	codingServer := httptest.NewServer(zaiCodingHandler(&codingHits, nil))
	defer codingServer.Close()

	provider := zai.New(zai.Config{
		AnthropicBaseURL: anthropicServer.URL,
		CodingBaseURL:    codingServer.URL,
		APIKey:           staticZAIKey,
	})
	got := [5]string{
		collectText(t, provider, "glm-4.7"),
		collectText(t, provider, "glm-5.3"),
		collectText(t, provider, "glm-5.4"),
		collectText(t, provider, "glm-5.4[1m]"),
		collectText(t, provider, "glm-5.3-flash"),
	}
	want := [5]string{"from-anthropic", "from-anthropic", "from-anthropic", "from-anthropic", "from-coding"}
	if got != want || anthropicHits.Load() != 4 || codingHits.Load() != 1 {
		t.Fatalf("routes = %q hits=(%d,%d)", got, anthropicHits.Load(), codingHits.Load())
	}
	if zai.UseAnthropicRoute("glm-5.3-flash") || !zai.UseAnthropicRoute("glm-4.7") {
		t.Fatalf("unexpected UseAnthropicRoute split")
	}
	checkZAIModels(t, provider)
}

func TestZAIAnthropicToolResultIDMirrorAndNonEmptyContent(t *testing.T) {
	t.Parallel()
	var zaiBodies, rawBodies [][]byte
	var mu sync.Mutex
	zaiServer := httptest.NewServer(zaiAnthropicHandler(&atomic.Int32{}, captureBody(&mu, &zaiBodies)))
	defer zaiServer.Close()
	rawServer := httptest.NewServer(zaiAnthropicHandler(&atomic.Int32{}, captureBody(&mu, &rawBodies)))
	defer rawServer.Close()

	req := model.Request{
		Model: "glm-5.4",
		Messages: []model.Message{
			{Role: "user", Text: "run tools"},
			{
				Role: "assistant",
				ToolCalls: []model.ToolCall{
					{ID: "call_abc", Name: "read", Args: jsontext.Value(`{}`)},
					{ID: "call_def", Name: "write", Args: jsontext.Value(`{}`)},
				},
			},
			{
				Role: "user",
				ToolResults: []model.ToolResult{
					{ID: "call_abc", Output: jsontext.Value(`""`)},
					{ID: "call_def", Output: jsontext.Value(`"done"`)},
				},
			},
		},
	}

	rawProvider := anthropic.New(anthropic.Config{BaseURL: rawServer.URL, APIKey: staticZAIKey})
	if text := collectRequestText(t, rawProvider, req); text != "from-anthropic" {
		t.Fatalf("raw anthropic text = %q", text)
	}
	rawResults := extractToolResults(t, rawBodies[0])
	if rawResults[0].ID != "" || rawResults[0].Content != "" {
		t.Fatalf("negative control failed: expected raw anthropic to omit id and keep empty content, got %+v", rawResults)
	}

	zaiProvider := zai.New(zai.Config{AnthropicBaseURL: zaiServer.URL, CodingBaseURL: zaiServer.URL, APIKey: staticZAIKey})
	if text := collectRequestText(t, zaiProvider, req); text != "from-anthropic" {
		t.Fatalf("zai anthropic text = %q", text)
	}
	assertMirroredToolResults(t, zaiBodies[0])
}

func assertMirroredToolResults(t *testing.T, body []byte) {
	t.Helper()
	zaiResults := extractToolResults(t, body)
	if len(zaiResults) != 2 {
		t.Fatalf("tool_results len = %d", len(zaiResults))
	}
	if zaiResults[0].ID != "call_abc" || zaiResults[0].ToolUseID != "call_abc" || zaiResults[0].Content != "(empty)" {
		t.Fatalf("first tool_result = %+v", zaiResults[0])
	}
	if zaiResults[1].ID != "call_def" || zaiResults[1].ToolUseID != "call_def" || zaiResults[1].Content != "done" {
		t.Fatalf("second tool_result = %+v", zaiResults[1])
	}
}

func TestZAICodingPaaSV4ThinkingToolStreamAndIdleTimeout(t *testing.T) {
	t.Parallel()
	var bodies [][]byte
	var mu sync.Mutex
	codingServer := httptest.NewServer(zaiCodingHandler(&atomic.Int32{}, captureBody(&mu, &bodies)))
	defer codingServer.Close()

	provider := zai.New(zai.Config{
		AnthropicBaseURL: codingServer.URL,
		CodingBaseURL:    codingServer.URL,
		APIKey:           staticZAIKey,
	})
	if text := collectText(t, provider, "glm-5.3-flash"); text != "from-coding" {
		t.Fatalf("flash text = %q", text)
	}
	assertCodingPayloadFields(t, bodies[0])

	if got := provider.CodingIdleTimeout(); got != 600*time.Second {
		t.Fatalf("zero retry CodingIdleTimeout = %v, want 600s", got)
	}
	defProvider := zai.New(zai.Config{Retry: model.DefaultRetryOptions(), APIKey: staticZAIKey})
	if got := defProvider.CodingIdleTimeout(); got != 600*time.Second {
		t.Fatalf("default retry CodingIdleTimeout = %v, want 600s", got)
	}
	customProvider := zai.New(zai.Config{Retry: model.RetryOptions{IdleTimeout: 900 * time.Second}, APIKey: staticZAIKey})
	if got := customProvider.CodingIdleTimeout(); got != 900*time.Second {
		t.Fatalf("custom retry CodingIdleTimeout = %v, want 900s", got)
	}
}

func TestZAIBaseURLOverride(t *testing.T) {
	t.Run("paas_v4_routes_all_models_to_coding", testZAIBaseURLPaaSV4)
	t.Run("bigmodel_host_routes_to_china_paas_v4", testZAIBaseURLBigModel)
	t.Run("origin_and_anthropic_override_preserve_split", testZAIBaseURLOriginAndAnthropic)
}

func testZAIBaseURLPaaSV4(t *testing.T) {
	var paths []string
	var bodies [][]byte
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		captureBody(&mu, &bodies)(w, r)
		writeCodingSSE(w)
	}))
	defer server.Close()

	t.Setenv("ZAI_BASE_URL", server.URL+"/api/coding/paas/v4")
	provider := zai.New(zai.Config{APIKey: staticZAIKey})
	if collectText(t, provider, "glm-5.4") != "from-coding" || collectText(t, provider, "glm-5.3-flash") != "from-coding" {
		t.Fatalf("expected coding responses for paas v4")
	}
	assertStringSlice(t, paths, []string{"/api/coding/paas/v4/chat/completions", "/api/coding/paas/v4/chat/completions"})
	assertCodingPayloadFields(t, bodies[0])
}

func testZAIBaseURLBigModel(t *testing.T) {
	var capturedHost, capturedPath string
	var capturedBody []byte
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			capturedHost = r.URL.Host
			capturedPath = r.URL.Path
			capturedBody, _ = io.ReadAll(r.Body)
			rec := httptest.NewRecorder()
			writeCodingSSE(rec)
			return rec.Result(), nil
		}),
	}
	t.Setenv("ZAI_BASE_URL", "https://open.bigmodel.cn")
	provider := zai.New(zai.Config{Client: client, APIKey: staticZAIKey})
	if got := collectText(t, provider, "glm-5.4"); got != "from-coding" {
		t.Fatalf("bigmodel text = %q", got)
	}
	if capturedHost != "open.bigmodel.cn" || capturedPath != "/api/coding/paas/v4/chat/completions" {
		t.Fatalf("target = %s%s", capturedHost, capturedPath)
	}
	assertCodingPayloadFields(t, capturedBody)
}

func testZAIBaseURLOriginAndAnthropic(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/messages") {
			writeAnthropicSSE(w)
			return
		}
		writeCodingSSE(w)
	}))
	defer server.Close()

	t.Setenv("ZAI_BASE_URL", server.URL)
	originProvider := zai.New(zai.Config{APIKey: staticZAIKey})
	if collectText(t, originProvider, "glm-5.4") != "from-anthropic" || collectText(t, originProvider, "glm-5.3-flash") != "from-coding" {
		t.Fatalf("origin split failed")
	}

	t.Setenv("ZAI_BASE_URL", server.URL+"/api/anthropic/v1")
	anthropicProvider := zai.New(zai.Config{APIKey: staticZAIKey})
	if collectText(t, anthropicProvider, "glm-5.4") != "from-anthropic" || collectText(t, anthropicProvider, "glm-5.3-flash") != "from-coding" {
		t.Fatalf("anthropic override split failed")
	}
	assertStringSlice(t, paths, []string{
		"/api/anthropic/v1/messages",
		"/api/coding/paas/v4/chat/completions",
		"/api/anthropic/v1/messages",
		"/api/coding/paas/v4/chat/completions",
	})
}

func assertStringSlice(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("paths = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paths[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func staticZAIKey(context.Context) (string, error) {
	return "key.secret", nil
}

func captureBody(mu *sync.Mutex, dst *[][]byte) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		*dst = append(*dst, body)
		mu.Unlock()
	}
}

type capturedToolResult struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
}

func extractToolResults(t *testing.T, body []byte) []capturedToolResult {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []jsontext.Value `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	var results []capturedToolResult
	for _, msg := range req.Messages {
		for _, raw := range msg.Content {
			var block capturedToolResult
			if err := json.Unmarshal(raw, &block); err == nil && block.Type == "tool_result" {
				results = append(results, block)
			}
		}
	}
	return results
}

func assertCodingPayloadFields(t *testing.T, body []byte) {
	t.Helper()
	var req struct {
		ToolStream bool `json:"tool_stream"`
		Thinking   struct {
			Type          string `json:"type"`
			ClearThinking *bool  `json:"clear_thinking"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal coding body: %v", err)
	}
	if !req.ToolStream {
		t.Fatalf("expected tool_stream=true in %s", string(body))
	}
	if req.Thinking.Type != "enabled" || req.Thinking.ClearThinking == nil || *req.Thinking.ClearThinking {
		t.Fatalf("thinking = %+v in %s", req.Thinking, string(body))
	}
}

func zaiAnthropicHandler(hits *atomic.Int32, hook http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/messages" {
			http.NotFound(w, r)
			return
		}
		if hook != nil {
			hook(w, r)
		}
		writeAnthropicSSE(w)
	}
}

func writeAnthropicSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, ""+
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n"+
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"from-anthropic\"}}\n\n"+
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

func zaiCodingHandler(hits *atomic.Int32, hook http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"glm-5.2"},{"id":"glm-5.4"}]}`)
		case "/chat/completions":
			if hook != nil {
				hook(w, r)
			}
			writeCodingSSE(w)
		default:
			http.NotFound(w, r)
		}
	}
}

func writeCodingSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, ""+
		"data: {\"choices\":[{\"delta\":{\"content\":\"from-coding\"}}]}\n\n"+
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
		"data: [DONE]\n\n")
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

func collectText(t *testing.T, provider model.Provider, modelID string) string {
	t.Helper()
	return collectRequestText(t, provider, model.Request{
		Model:    modelID,
		Messages: []model.Message{{Role: "user", Text: "hi"}},
	})
}

func collectRequestText(t *testing.T, provider model.Provider, req model.Request) string {
	t.Helper()
	stream, err := provider.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for event := range stream.Events() {
		switch e := event.(type) {
		case model.TextDelta:
			text += e.Text
		case model.Error:
			t.Fatalf("stream error for %s: %v", req.Model, e.Err)
		}
	}
	return text
}
