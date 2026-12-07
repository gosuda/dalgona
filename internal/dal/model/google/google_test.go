package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/internal/dal/model"
)

type streamSummary struct {
	text      string
	reasoning string
	calls     []model.ToolCall
	usage     model.Usage
	stop      string
	failure   *model.Error
}

func TestStreamFixture(t *testing.T) {
	t.Parallel()
	fixture, err := os.ReadFile("testdata/basic.sse")
	if err != nil {
		t.Fatal(err)
	}
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(fixture)
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if summary.failure != nil {
		t.Fatalf("stream error: %v", summary.failure.Err)
	}
	if summary.text != "hello" || summary.reasoning != "think" {
		t.Fatalf("text = %q, reasoning = %q", summary.text, summary.reasoning)
	}
	assertFixtureCall(t, summary.calls)
	assertFixtureUsage(t, summary)
}

func assertFixtureCall(t *testing.T, calls []model.ToolCall) {
	t.Helper()
	if len(calls) != 1 || calls[0].ID != "call-1" || string(calls[0].Args) != `{"path":"a"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

func assertFixtureUsage(t *testing.T, summary streamSummary) {
	t.Helper()
	if summary.usage != (model.Usage{Input: 17, Output: 7, CacheRead: 3}) || summary.stop != "toolUse" {
		t.Fatalf("usage = %+v, stop = %q", summary.usage, summary.stop)
	}
}

func TestStreamArrayData(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1}}]\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if summary.failure != nil || summary.text != "hello" || summary.stop != "stop" {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestRequestBody(t *testing.T) {
	t.Parallel()
	var body []byte
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	request := model.Request{
		Model:  "gemini-test",
		System: "system text",
		Messages: []model.Message{
			{Role: "assistant", Text: "prior", Reasoning: "why", ToolCalls: []model.ToolCall{{ID: "call-1", Name: "read", Args: jsontext.Value(`{"path":"a"}`)}}},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "call-1", Output: jsontext.Value(`"done"`)}}},
		},
		Tools: []model.Tool{{
			Name:       "read",
			Parameters: jsontext.Value(`{"type":"object","properties":{"mode":{"type":"string","const":"fast"}}}`),
		}},
		Reasoning: "high",
	}
	_ = collectStream(t, provider, request)
	assertRequestBody(t, body)
}

func TestFreeformToolRoundTrip(t *testing.T) {
	t.Parallel()
	var body []byte
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"id\":\"p\",\"name\":\"apply_patch\",\"args\":{\"input\":\"patch\"}}}]},\"finishReason\":\"STOP\"}]}\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	request := model.Request{
		Model:    "gemini-test",
		Messages: []model.Message{{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "p", Name: "apply_patch", Args: jsontext.Value("patch"), Freeform: true}}}},
		Tools:    []model.Tool{{Name: "apply_patch", Freeform: true}},
	}
	summary := collectStream(t, provider, request)
	if summary.failure != nil || len(summary.calls) != 1 || !summary.calls[0].Freeform || string(summary.calls[0].Args) != "patch" {
		t.Fatalf("summary = %+v", summary)
	}
	if !bytes.Contains(body, []byte(`"args":{"input":"patch"}`)) {
		t.Fatalf("freeform history = %s", body)
	}
}

func TestSchemaConstRewrite(t *testing.T) {
	t.Parallel()
	var buffer bytes.Buffer
	encoder := model.NewJSONEncoder(&buffer)
	schema := jsontext.Value(`{"type":"object","properties":{"const":{"type":"string","const":"x"},"o":{"const":{"a":1}},"z":{"const":null},"n":{"anyOf":[{"const":3}]}},"default":{"const":1}}`)
	if err := encodeSchema(encoder, schema); err != nil {
		t.Fatal(err)
	}
	want := `{"type":"object","properties":{"const":{"type":"string","enum":["x"]},"o":{"const":{"a":1}},"z":{"enum":[null]},"n":{"anyOf":[{"enum":[3]}]}},"default":{"const":1}}`
	if got := strings.TrimSpace(buffer.String()); got != want {
		t.Fatalf("schema = %s\nwant     %s", got, want)
	}
	for _, keyword := range []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"} {
		var named bytes.Buffer
		input := `{"` + keyword + `":{"const":{"const":"x"},"enum":{"const":{"a":1}}},"const":2}`
		if err := encodeSchema(model.NewJSONEncoder(&named), jsontext.Value(input)); err != nil {
			t.Fatal(err)
		}
		wantNamed := `{"` + keyword + `":{"const":{"enum":["x"]},"enum":{"const":{"a":1}}},"enum":[2]}`
		if got := strings.TrimSpace(named.String()); got != wantNamed {
			t.Fatalf("schema = %s\nwant     %s", got, wantNamed)
		}
	}
}

func TestPromptBlockFails(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}\n\n"))
	})
	retry := fastRetry()
	var retries int
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries++ }
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: retry})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if summary.failure == nil || summary.stop != "" || retries != 0 || !bytes.Contains(summary.failure.Body, []byte("SAFETY")) {
		t.Fatalf("summary = %+v, retries = %d", summary, retries)
	}
}

func TestSecondCandidateIgnored(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"first\"}]},\"finishReason\":\"STOP\"},{\"content\":{\"parts\":[{\"text\":\"second\"}]},\"finishReason\":\"SAFETY\"}]}\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if summary.failure != nil || summary.text != "first" || summary.stop != "stop" {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestModels(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1beta/models", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageToken") == "next" {
			_, _ = w.Write([]byte(`{"models":[{"name":"models/configured","supportedGenerationMethods":["generateContent"]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"models/large","inputTokenLimit":1000000,"outputTokenLimit":65536,"supportedGenerationMethods":["generateContent"]},{"name":"models/embed","supportedGenerationMethods":["embedContent"]},{"name":"models/bare","inputTokenLimit":4096},{"name":"models/empty","supportedGenerationMethods":[]}],"nextPageToken":"next"}`))
	})
	server := newProviderOnlyServer(t, http.MethodGet, "/v1beta/models", mux)
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, ContextWindows: map[string]int{"configured": 64000}})
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Model{
		{ID: "large", Context: 1000000, MaxOutput: 65536, ToolChoice: true, Images: true},
		{ID: "configured", Context: 64000, ToolChoice: true, Images: true},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

func TestModelsRepeatedPageToken(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1beta/models", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"models":[],"nextPageToken":"next"}`))
	})
	server := newProviderOnlyServer(t, http.MethodGet, "/v1beta/models", mux)
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	_, err := provider.Models(t.Context())
	if err == nil || !strings.Contains(err.Error(), "repeated token") {
		t.Fatalf("err = %v, want repeated page token error", err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests = %d, want 2 (stop at the repeated token)", got)
	}
}

func TestModelsHTTPError(t *testing.T) {
	t.Parallel()
	server := newProviderOnlyServer(t, http.MethodGet, "/v1beta/models", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("upstream boom"))
	}))
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	_, err := provider.Models(t.Context())
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "upstream boom") {
		t.Fatalf("err = %v, want http 500 with body", err)
	}
}

func TestMalformedEventRetainsBody(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"candidates\":7}\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if summary.failure == nil || string(summary.failure.Body) != `{"candidates":7}` {
		t.Fatalf("failure = %+v", summary.failure)
	}
}

type retryScenario struct {
	name         string
	handler      http.HandlerFunc
	startTimeout time.Duration
	wantRetries  int
	wantError    bool
}

func TestRetryContract(t *testing.T) {
	t.Parallel()
	scenarios := []retryScenario{
		{name: "two rate limits then success", handler: rateLimitHandler(), wantRetries: 2},
		{name: "in-band rate limit", handler: inBandRateLimitHandler(), wantRetries: 1},
		{name: "bad request", handler: badRequestHandler, wantError: true},
		{name: "tool call then drop", handler: toolDropHandler, wantError: true},
		{name: "headers then silence", handler: silentHandler, startTimeout: 100 * time.Millisecond, wantRetries: 3, wantError: true},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			runRetryScenario(t, scenario)
		})
	}
}

func rateLimitHandler() http.HandlerFunc {
	var requests atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	}
}

func inBandRateLimitHandler() http.HandlerFunc {
	var requests atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = w.Write([]byte("{\"error\":{\"code\":429,\"message\":\"slow down\"}}\n"))
			return
		}
		_, _ = w.Write(successFixture())
	}
}

func badRequestHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"error":{"message":"bad"}}`))
}

func toolDropHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"id\":\"c\",\"name\":\"read\",\"args\":{}}}]}}]}\n\n"))
}

func silentHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	<-r.Context().Done()
}

func runRetryScenario(t *testing.T, scenario retryScenario) {
	t.Helper()
	server := newStreamServer(t, scenario.handler)
	retry := fastRetry()
	retry.StartTimeout = scenario.startTimeout
	var retries int
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries++ }
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: retry})
	summary := collectStream(t, provider, model.Request{Model: "gemini-test"})
	if retries != scenario.wantRetries || (summary.failure != nil) != scenario.wantError {
		t.Fatalf("retries = %d, failure = %+v; want %d, error %v", retries, summary.failure, scenario.wantRetries, scenario.wantError)
	}
}

func testKey(context.Context) (string, error) { return "test", nil }

const streamPath = "/v1beta/models/gemini-test:streamGenerateContent"

func newStreamServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return newProviderOnlyServer(t, http.MethodPost, streamPath, handler)
}

func newProviderOnlyServer(t *testing.T, method, path string, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || r.URL.Path != path || r.Header.Get("x-goog-api-key") != "test" {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func fastRetry() model.RetryOptions {
	return model.RetryOptions{
		Sleep:  func(context.Context, time.Duration) error { return nil },
		Random: func() float64 { return 0.5 },
	}
}

func successFixture() []byte {
	return []byte("data: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1}}\n\n")
}

func collectStream(t *testing.T, provider *Provider, request model.Request) streamSummary {
	t.Helper()
	stream, err := provider.Stream(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var summary streamSummary
	for event := range stream.Events() {
		switch value := event.(type) {
		case model.TextDelta:
			summary.text += value.Text
		case model.ReasoningDelta:
			summary.reasoning += value.Text
		case model.ToolCall:
			summary.calls = append(summary.calls, value)
		case model.Usage:
			summary.usage = value
		case model.Done:
			summary.stop = value.StopReason
		case model.Error:
			summary.failure = &value
		}
	}
	return summary
}

func assertRequestBody(t *testing.T, body []byte) {
	t.Helper()
	var value struct {
		System struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text         string `json:"text"`
				Thought      bool   `json:"thought"`
				FunctionCall *struct {
					ID   string         `json:"id"`
					Name string         `json:"name"`
					Args jsontext.Value `json:"args"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					ID       string `json:"id"`
					Name     string `json:"name"`
					Response struct {
						Output string `json:"output"`
					} `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
		Tools []struct {
			Declarations []struct {
				Name       string         `json:"name"`
				Parameters jsontext.Value `json:"parametersJsonSchema"`
			} `json:"functionDeclarations"`
		} `json:"tools"`
		Generation struct {
			Thinking struct {
				Include bool   `json:"includeThoughts"`
				Level   string `json:"thinkingLevel"`
			} `json:"thinkingConfig"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	assertContents(t, value.Contents)
	if len(value.System.Parts) != 1 || value.System.Parts[0].Text != "system text" {
		t.Fatalf("system = %+v", value.System)
	}
	if len(value.Tools) != 1 || !bytes.Contains(value.Tools[0].Declarations[0].Parameters, []byte(`"enum":["fast"]`)) {
		t.Fatalf("tools = %+v", value.Tools)
	}
	if !value.Generation.Thinking.Include || value.Generation.Thinking.Level != "HIGH" {
		t.Fatalf("thinking = %+v", value.Generation.Thinking)
	}
}

func assertContents(t *testing.T, contents []struct {
	Role  string `json:"role"`
	Parts []struct {
		Text         string `json:"text"`
		Thought      bool   `json:"thought"`
		FunctionCall *struct {
			ID   string         `json:"id"`
			Name string         `json:"name"`
			Args jsontext.Value `json:"args"`
		} `json:"functionCall"`
		FunctionResponse *struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Response struct {
				Output string `json:"output"`
			} `json:"response"`
		} `json:"functionResponse"`
	} `json:"parts"`
},
) {
	t.Helper()
	if len(contents) != 2 || contents[0].Role != "model" || contents[1].Role != "user" {
		t.Fatalf("contents = %+v", contents)
	}
	if len(contents[0].Parts) == 0 || !contents[0].Parts[0].Thought || contents[0].Parts[0].Text != "why" {
		t.Fatalf("reasoning part = %+v", contents[0].Parts)
	}
	call := contents[0].Parts[len(contents[0].Parts)-1].FunctionCall
	response := contents[1].Parts[0].FunctionResponse
	assertFunctionCall(t, call)
	assertFunctionResponse(t, response)
}

func assertFunctionCall(t *testing.T, call *struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args jsontext.Value `json:"args"`
},
) {
	t.Helper()
	if call == nil || call.Name != "read" || call.ID != "call-1" {
		t.Fatalf("call = %+v", call)
	}
}

func assertFunctionResponse(t *testing.T, response *struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Response struct {
		Output string `json:"output"`
	} `json:"response"`
},
) {
	t.Helper()
	if response == nil || response.Name != "read" || response.Response.Output != "done" {
		t.Fatalf("response = %+v", response)
	}
}

type googlePart struct {
	Text       string `json:"text"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
}

type googleContent struct {
	Role  string       `json:"role"`
	Parts []googlePart `json:"parts"`
}

func googleContents(t *testing.T, message model.Message) googleContent {
	t.Helper()
	body, err := EncodeRequest(model.Request{Messages: []model.Message{message}})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Contents []googleContent `json:"contents"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	if len(value.Contents) != 1 {
		t.Fatalf("contents = %d, want 1: %s", len(value.Contents), body)
	}
	return value.Contents[0]
}

func googleInlineBytes(t *testing.T, part googlePart, wantMime string) []byte {
	t.Helper()
	if part.InlineData == nil {
		t.Fatalf("part %+v carries no inlineData", part)
	}
	if part.InlineData.MimeType != wantMime {
		t.Fatalf("inlineData mimeType = %q, want %s", part.InlineData.MimeType, wantMime)
	}
	data, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
	if err != nil {
		t.Fatalf("inlineData data %q is not standard base64: %v", part.InlineData.Data, err)
	}
	return data
}

func TestEncodeContentsSendsInlineData(t *testing.T) {
	t.Parallel()
	png := []byte("\x89PNG\r\n\x1a\n")
	content := googleContents(t, model.Message{Role: "user", Text: "What is this?", Images: []model.Image{{Mime: "image/png", Data: png}}})
	if content.Role != "user" || len(content.Parts) != 2 {
		t.Fatalf("content = %+v, want user with an image and a text", content)
	}
	if data := googleInlineBytes(t, content.Parts[0], "image/png"); !bytes.Equal(data, png) {
		t.Fatalf("inlineData bytes = %x, want the submitted PNG", data)
	}
	if content.Parts[1].InlineData != nil || content.Parts[1].Text != "What is this?" {
		t.Fatalf("text part = %+v, want the prompt after the image", content.Parts[1])
	}
	gif := []byte("GIF89a")
	gifContent := googleContents(t, model.Message{Role: "user", Images: []model.Image{{Mime: "image/gif", Data: gif}}})
	if gifContent.Role != "user" || len(gifContent.Parts) != 1 {
		t.Fatalf("image-only content = %+v, want user with one image", gifContent)
	}
	if data := googleInlineBytes(t, gifContent.Parts[0], "image/gif"); !bytes.Equal(data, gif) {
		t.Fatalf("inlineData bytes = %x, want %x", data, gif)
	}
	requireTextOnlyContents(t, googleContents(t, model.Message{Role: "user", Text: "What is this?"}))
	requireImageOnlyContents(t, googleContents(t, model.Message{Role: "user", Images: []model.Image{{Mime: "image/png", Data: png}}}), png)
}

func requireTextOnlyContents(t *testing.T, plain googleContent) {
	t.Helper()
	if len(plain.Parts) != 1 || plain.Parts[0].InlineData != nil || plain.Parts[0].Text != "What is this?" {
		t.Fatalf("text-only parts = %+v, want one text part", plain.Parts)
	}
}

func requireImageOnlyContents(t *testing.T, contents googleContent, png []byte) {
	t.Helper()
	if len(contents.Parts) != 1 {
		t.Fatalf("image-only parts = %d, want 1", len(contents.Parts))
	}
	if data := googleInlineBytes(t, contents.Parts[0], "image/png"); !bytes.Equal(data, png) {
		t.Fatalf("image-only inlineData bytes = %x, want the submitted PNG", data)
	}
}
