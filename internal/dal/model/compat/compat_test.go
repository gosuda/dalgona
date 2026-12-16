package compat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	model "github.com/gosuda/dalgona/llm"
)

type stubTransport struct {
	fn func(*http.Request) (*http.Response, error)
}

func (s *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return s.fn(req)
}

func newStubClient(fn func(*http.Request) (*http.Response, error)) *http.Client {
	return &http.Client{Transport: &stubTransport{fn: fn}}
}

type fakeStream struct {
	events chan model.Event
	err    error
}

func newFakeStream(events []model.Event, err error) *fakeStream {
	ch := make(chan model.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return &fakeStream{events: ch, err: err}
}

func (s *fakeStream) Next(ctx context.Context) (model.Event, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			if s.err != nil {
				return nil, s.err
			}
			return nil, io.EOF
		}
		return ev, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *fakeStream) Events() <-chan model.Event { return s.events }
func (s *fakeStream) Err() error                 { return s.err }
func (s *fakeStream) Close() error               { return nil }

func drainStream(t *testing.T, stream model.Stream) []model.Event {
	t.Helper()
	var out []model.Event
	for {
		ev, err := stream.Next(t.Context())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("stream.Next: %v", err)
		}
		out = append(out, ev)
	}
}

func makeFakeJWT(t *testing.T, payload string) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	body := base64.RawURLEncoding.EncodeToString([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString([]byte("signature"))
	return hdr + "." + body + "." + sig
}

func staticKey(key string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return key, nil }
}

func sseChatResponse(chunks ...string) *http.Response {
	var buf bytes.Buffer
	for _, chunk := range chunks {
		buf.WriteString("data: ")
		buf.WriteString(chunk)
		buf.WriteString("\n\n")
	}
	buf.WriteString("data: [DONE]\n\n")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(buf.Bytes())),
	}
}

func sseResponsesOK(text string) *http.Response {
	escaped, _ := json.Marshal(text)
	payload := "event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","delta":` + string(escaped) + "}\n\n" +
		"event: response.completed\n" +
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
}

func sseAnthropicOK(text string) *http.Response {
	escaped, _ := json.Marshal(text)
	payload := "event: message_start\n" +
		`data: {"type":"message_start","message":{"usage":{"input_tokens":1}}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + string(escaped) + "}}\n\n" +
		"event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n\n" +
		"event: message_stop\n" +
		`data: {"type":"message_stop"}` + "\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
}

func sseGoogleOK(text string) *http.Response {
	escaped, _ := json.Marshal(text)
	payload := `data: {"candidates":[{"content":{"parts":[{"text":` + string(escaped) + `}]},"finishReason":"STOP"}]}` + "\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
}

func TestTransportRewritesHeadersAndBodyWithoutMutatingCallerClient(t *testing.T) {
	var seenHeader string
	var seenBody JSONObject
	baseTransport := &stubTransport{fn: func(req *http.Request) (*http.Response, error) {
		seenHeader = req.Header.Get("X-Compat-Test")
		raw, _ := io.ReadAll(req.Body)
		seenBody = decodeBodyJSON(t, raw)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}}
	baseClient := &http.Client{Transport: baseTransport}
	wrapped := WrapClient(baseClient, &Transport{
		Before: func(req *http.Request, meta RequestMeta) error {
			req.Header.Set("X-Compat-Test", meta.SessionID)
			return nil
		},
		TransformBody: func(body []byte, _ *http.Request, _ RequestMeta) ([]byte, error) {
			obj := decodeBodyJSON(t, body)
			_ = obj.Set("injected", true)
			return MarshalJSONObject(obj)
		},
	})
	if baseClient.Transport != baseTransport {
		t.Fatal("WrapClient mutated caller http.Client transport")
	}
	ctx := WithRequestMeta(t.Context(), RequestMeta{SessionID: "sess-123"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.test/v1/chat", strings.NewReader(`{"model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := wrapped.Do(req)
	if err != nil {
		t.Fatalf("wrapped.Do: %v", err)
	}
	_ = resp.Body.Close()
	if seenHeader != "sess-123" || string(seenBody["injected"]) != "true" {
		t.Fatalf("header=%q injected=%s", seenHeader, seenBody["injected"])
	}
}

func TestTransportBeforeErrorAbortsBeforeNetwork(t *testing.T) {
	called := false
	client := WrapClient(newStubClient(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected network call")
	}), &Transport{
		Before: func(*http.Request, RequestMeta) error {
			return errors.New("blocked by policy")
		},
	})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.test/v1", strings.NewReader(`{}`))
	if _, err := client.Do(req); err == nil {
		t.Fatal("expected error from Before hook")
	}
	if called {
		t.Fatal("network transport was invoked despite Before hook error")
	}
}

func TestCumulativeReasoningDedupFilter(t *testing.T) {
	rawEvents := []model.Event{
		model.ReasoningDelta{Text: "Step 1"},
		model.ReasoningDelta{Text: "Step 1. Step 2"},
		model.TextDelta{Text: "Answer"},
		model.ReasoningDelta{Text: "Step 1. Step 2"},
		model.Done{StopReason: "stop"},
	}

	unfiltered := drainStream(t, newFakeStream(rawEvents, nil))
	var rawReasoning strings.Builder
	for _, ev := range unfiltered {
		if rd, ok := ev.(model.ReasoningDelta); ok {
			rawReasoning.WriteString(rd.Text)
		}
	}
	if rawReasoning.String() == "Step 1. Step 2" {
		t.Fatal("negative control failed: unfiltered stream should duplicate cumulative snapshots")
	}

	filtered := drainStream(t, NewStreamFilter(newFakeStream(rawEvents, nil), CumulativeReasoningDedupFilter()))
	var gotReasoning strings.Builder
	var gotText strings.Builder
	for _, ev := range filtered {
		switch v := ev.(type) {
		case model.ReasoningDelta:
			gotReasoning.WriteString(v.Text)
		case model.TextDelta:
			gotText.WriteString(v.Text)
		}
	}
	if gotReasoning.String() != "Step 1. Step 2" {
		t.Fatalf("deduped reasoning = %q, want %q", gotReasoning.String(), "Step 1. Step 2")
	}
	if gotText.String() != "Answer" {
		t.Fatalf("text = %q, want Answer", gotText.String())
	}
}

func TestStripBearerPrefix(t *testing.T) {
	cases := map[string]string{
		"sk-abc":              "sk-abc",
		"Bearer sk-abc":       "sk-abc",
		"bearer   sk-abc  ":   "sk-abc",
		"Bearer Bearer sk-12": "sk-12",
		"  ":                  "",
	}
	for in, want := range cases {
		if got := StripBearerPrefix(in); got != want {
			t.Errorf("StripBearerPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateInlineOnlyImages(t *testing.T) {
	inlineObj := decodeBodyJSON(t, []byte(`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`))
	if err := ValidateInlineOnlyImages(inlineObj); err != nil {
		t.Fatalf("inline data URL rejected: %v", err)
	}

	remoteObj := decodeBodyJSON(t, []byte(`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`))
	if err := ValidateInlineOnlyImages(remoteObj); err == nil {
		t.Fatal("expected remote image URL to be rejected")
	}
}

func TestCatalogMergeFilterAndContextWindowOverrides(t *testing.T) {
	cat := Catalog{
		Seeded: []model.Model{
			{ID: "m-alpha", Context: 200000, MaxOutput: 64000, Efforts: []string{"low", "high"}, ToolChoice: true, Images: true},
			{ID: "m-seed-only", Context: 100000, MaxOutput: 32000, ToolChoice: true},
		},
		Filter: func(item model.Model) bool {
			return !strings.Contains(item.ID, "embed")
		},
		ContextWindows: map[string]int{"m-alpha": 512000},
	}
	got := cat.Apply([]model.Model{
		{ID: "m-alpha", Context: 128000},
		{ID: "text-embedding-3-small", Context: 8192},
	})
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2: %+v", len(got), got)
	}
	if got[0].ID != "m-alpha" || got[0].Context != 512000 || got[0].MaxOutput != 64000 || !got[0].Images {
		t.Fatalf("merged m-alpha = %+v", got[0])
	}
	if !slices.Equal(got[0].Efforts, []string{"low", "high"}) {
		t.Fatalf("efforts = %v, want [low high]", got[0].Efforts)
	}
	if got[1].ID != "m-seed-only" {
		t.Fatalf("second model = %+v, want m-seed-only", got[1])
	}
}

func TestNewDispatchesAllBuiltInCompatProfiles(t *testing.T) {
	ids := []string{
		"openrouter", "deepseek", "opencode-go", "commandcode",
		"minimax", "qwen", "kimi", "moonshot", "openai", "xai",
	}
	for _, id := range ids {
		router, ok := New(id, ProviderConfig{APIKey: staticKey("k")})
		if !ok || router == nil {
			t.Fatalf("New(%q) = (%v, %v), want non-nil router", id, router, ok)
		}
		if !router.SendsImages() {
			t.Fatalf("router %q SendsImages() = false, want true", id)
		}
	}
	if _, ok := New("unknown-provider", ProviderConfig{}); ok {
		t.Fatal("New(unknown-provider) unexpectedly succeeded")
	}
}

func TestRouterModelsRejectsMissingListBackend(t *testing.T) {
	for name, seeds := range map[string][]model.Model{
		"seeded": {{ID: "seed-only"}},
		"empty":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			router := NewRouter(RouterConfig{
				ProviderID:     "catalog-test",
				ListWire:       WireGoogle,
				FallbackOnList: true,
				Catalog:        Catalog{Seeded: seeds},
			})
			models, err := router.Models(t.Context())
			if err == nil || !strings.Contains(err.Error(), "catalog-test") || !strings.Contains(err.Error(), "google") {
				t.Errorf("Models error = %v, want missing Google backend for catalog-test", err)
			}
			if len(models) != 0 {
				t.Errorf("Models offered %v without a listing backend", models)
			}
		})
	}
}

func TestRouterModelsFallbackAndAuthFailure(t *testing.T) {
	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv404.Close()

	mm := NewMiniMax(ProviderConfig{BaseURL: srv404.URL + "/anthropic", APIKey: staticKey("k")})
	models, err := mm.Models(t.Context())
	if err != nil {
		t.Fatalf("MiniMax Models 404 fallback failed: %v", err)
	}
	if len(models) < 4 || models[0].ID != "MiniMax-M4" || models[0].MaxOutput != 262144 {
		t.Fatalf("MiniMax fallback models = %+v", models)
	}

	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv401.Close()

	mmAuth := NewMiniMax(ProviderConfig{BaseURL: srv401.URL + "/anthropic", APIKey: staticKey("bad")})
	if _, err := mmAuth.Models(t.Context()); err == nil {
		t.Fatal("expected 401 auth failure to propagate instead of silently falling back")
	}
}

func decodeBodyJSON(t *testing.T, raw []byte) JSONObject {
	t.Helper()
	obj, err := ParseJSONObject(raw)
	if err != nil {
		t.Fatalf("ParseJSONObject(%s): %v", raw, err)
	}
	return obj
}

func rawJSONString(val jsontext.Value) string {
	var s string
	if err := json.Unmarshal(val, &s); err != nil {
		return ""
	}
	return s
}
