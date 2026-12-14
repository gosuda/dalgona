package anthropic

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	json "encoding/json/v2"

	model "github.com/gosuda/dalgona/llm"
)

func TestStreamConcatenatesMultiChunkSignatureDelta(t *testing.T) {
	t.Parallel()
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step 1"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-part-1."}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-part-2."}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-part-3"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call-1","name":"read","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "claude-opus-5-5", Reasoning: "high"})
	if summary.failure != nil {
		t.Fatalf("stream error: %v", summary.failure.Err)
	}
	if len(summary.calls) != 1 || summary.calls[0].Signature != "sig-part-1.sig-part-2.sig-part-3" {
		t.Fatalf("calls = %+v, want concatenated signature", summary.calls)
	}
}

func TestStreamHandoffResetsAccumulatedSignature(t *testing.T) {
	t.Parallel()
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"stale-sig."}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"fallback","from":{"model":"a"},"to":{"model":"b"}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"signature_delta","signature":"fresh-1."}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"signature_delta","signature":"fresh-2"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"call-1","name":"read","input":{}}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":3}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "claude-opus-5-5", Reasoning: "high"})
	if summary.failure != nil {
		t.Fatalf("stream error: %v", summary.failure.Err)
	}
	if len(summary.calls) != 1 || summary.calls[0].Signature != "fresh-1.fresh-2" {
		t.Fatalf("calls = %+v, want fresh-1.fresh-2 without stale prefix", summary.calls)
	}
}

type thinkingRequestBody struct {
	MaxTokens int `json:"max_tokens"`
	Thinking  struct {
		Type         string `json:"type"`
		Display      string `json:"display"`
		BudgetTokens int    `json:"budget_tokens"`
	} `json:"thinking"`
	OutputConfig struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
}

type thinkingCase struct {
	modelID      string
	reasoning    string
	wantMax      int
	wantType     string
	wantBudget   int
	wantEffort   string
	wantNoConfig bool
}

func TestEncodeThinkingGatingAndMaxTokensCeiling(t *testing.T) {
	t.Parallel()
	cases := []thinkingCase{
		{modelID: "claude-opus-5-5", reasoning: "high", wantMax: 128000, wantType: "adaptive", wantEffort: "high"},
		{modelID: "claude-sonnet-4-6", reasoning: "medium", wantMax: 64000, wantType: "adaptive", wantEffort: "medium"},
		{modelID: "claude-haiku-5-5", reasoning: "high", wantMax: 128000, wantType: "adaptive", wantEffort: "high"},
		{modelID: "claude-fable-5-1", reasoning: "xhigh", wantMax: 128000, wantType: "adaptive", wantEffort: "xhigh"},
		{modelID: "claude-sonnet-4-5-20250929", reasoning: "high", wantMax: 64000, wantType: "enabled", wantBudget: 16384, wantNoConfig: true},
		{modelID: "claude-haiku-4-5-20251001", reasoning: "medium", wantMax: 64000, wantType: "enabled", wantBudget: 8192, wantNoConfig: true},
		{modelID: "claude-3-7-sonnet-20250219", reasoning: "high", wantMax: 64000, wantType: "enabled", wantBudget: 16384, wantNoConfig: true},
		{modelID: "claude-opus-4-5-20251101", reasoning: "xhigh", wantMax: 64000, wantType: "enabled", wantBudget: 32768, wantEffort: "xhigh"},
		{modelID: "claude-opus-4-1-20250805", reasoning: "max", wantMax: 32000, wantType: "enabled", wantBudget: 28000, wantNoConfig: true},
		{modelID: "claude-3-5-haiku-20241022", reasoning: "high", wantMax: 8192, wantNoConfig: true},
		{modelID: "glm-5.3", reasoning: "high", wantMax: 131072, wantType: "enabled", wantBudget: 16384, wantEffort: "high"},
	}
	for _, tc := range cases {
		t.Run(tc.modelID+"/"+tc.reasoning, func(t *testing.T) {
			t.Parallel()
			body := captureEncodedBody(t, model.Request{Model: tc.modelID, Reasoning: tc.reasoning, Messages: []model.Message{{Role: "user", Text: "hi"}}})
			var parsed thinkingRequestBody
			if err := json.Unmarshal(body, &parsed); err != nil {
				t.Fatalf("unmarshal %s: %v", body, err)
			}
			assertThinkingPayload(t, body, parsed, tc)
		})
	}
}

func assertThinkingPayload(t *testing.T, body []byte, parsed thinkingRequestBody, tc thinkingCase) {
	t.Helper()
	if parsed.MaxTokens != tc.wantMax {
		t.Fatalf("max_tokens = %d, want %d\nbody=%s", parsed.MaxTokens, tc.wantMax, body)
	}
	if parsed.Thinking.Type != tc.wantType || parsed.Thinking.BudgetTokens != tc.wantBudget {
		t.Fatalf("thinking = %+v, want type=%q budget=%d\nbody=%s", parsed.Thinking, tc.wantType, tc.wantBudget, body)
	}
	if tc.wantBudget > 0 && parsed.MaxTokens <= parsed.Thinking.BudgetTokens {
		t.Fatalf("max_tokens (%d) must exceed budget_tokens (%d)", parsed.MaxTokens, parsed.Thinking.BudgetTokens)
	}
	if parsed.OutputConfig.Effort != tc.wantEffort {
		t.Fatalf("output_config.effort = %q, want %q\nbody=%s", parsed.OutputConfig.Effort, tc.wantEffort, body)
	}
	if tc.wantNoConfig && strings.Contains(string(body), `"output_config"`) {
		t.Fatalf("unexpected output_config in %s", body)
	}
}

func captureEncodedBody(t *testing.T, req model.Request) []byte {
	t.Helper()
	var body []byte
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, req)
	if summary.failure != nil {
		t.Fatalf("stream error: %v", summary.failure.Err)
	}
	return body
}

func TestAuthorizeSetupTokenUsesBearerAndBetaHeaders(t *testing.T) {
	static := func(value string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return value, nil }
	}
	t.Run("setup-token from APIKey callback", func(t *testing.T) {
		assertAuthorizedHeaders(t, New(Config{APIKey: static("sk-ant-oat01-setup-123")}), "Bearer sk-ant-oat01-setup-123", oauthBetaHeader, "")
	})
	t.Run("setup-token from ANTHROPIC_API_KEY env", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-oat01-env-456")
		assertAuthorizedHeaders(t, New(Config{}), "Bearer sk-ant-oat01-env-456", oauthBetaHeader, "")
	})
	t.Run("regular api key negative control", func(t *testing.T) {
		assertAuthorizedHeaders(t, New(Config{APIKey: static("sk-ant-api03-regular-key")}), "", "", "sk-ant-api03-regular-key")
	})
}

func assertAuthorizedHeaders(t *testing.T, provider *Provider, wantAuth, wantBeta, wantAPIKey string) {
	t.Helper()
	header := http.Header{}
	if err := provider.authorize(t.Context(), header); err != nil {
		t.Fatal(err)
	}
	if header.Get("Authorization") != wantAuth || header.Get("anthropic-beta") != wantBeta || header.Get("x-api-key") != wantAPIKey {
		t.Fatalf("headers = %v, want auth=%q beta=%q key=%q", header, wantAuth, wantBeta, wantAPIKey)
	}
}

func TestTextOnlyThinkingSignatureCacheAndBound(t *testing.T) {
	t.Parallel()
	var lastBody atomic.Pointer[[]byte]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		lastBody.Store(&raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, textOnlyThinkingSSE("answer-unique-1", "reason-unique-1", "sig-a.", "sig-b"))
	}))
	defer server.Close()
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	first := collectStream(t, provider, model.Request{Model: "claude-opus-5-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "q1"}}})
	if first.failure != nil || first.text != "answer-unique-1" || first.reasoning != "reason-unique-1" {
		t.Fatalf("first = %+v", first)
	}
	second := collectStream(t, provider, model.Request{
		Model:     "claude-opus-5-5",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "q1"},
			{Role: "assistant", Text: "answer-unique-1", Reasoning: "reason-unique-1"},
			{Role: "user", Text: "q2"},
		},
	})
	if second.failure != nil {
		t.Fatalf("second error: %v", second.failure.Err)
	}
	content := assistantContent(t, decodeSignatureRequest(t, *lastBody.Load()))
	if len(content) != 2 || content[0].Type != "thinking" || content[0].Signature != "sig-a.sig-b" || content[1].Type != "text" {
		t.Fatalf("replayed content = %+v, want thinking(sig-a.sig-b) + text", content)
	}
	assertDisabledReasoningDropsCachedSignature(t, provider, "answer-unique-1", "reason-unique-1", &lastBody)
	assertUncachedTextTurnOmitsSignature(t, provider, &lastBody)
	assertAnthropicCacheEvictsAt256(t)
}

func assertDisabledReasoningDropsCachedSignature(t *testing.T, provider *Provider, text, reasoning string, lastBody *atomic.Pointer[[]byte]) {
	t.Helper()
	_ = collectStream(t, provider, model.Request{
		Model: "claude-opus-5-5",
		Messages: []model.Message{
			{Role: "assistant", Text: text, Reasoning: reasoning},
			{Role: "user", Text: "follow-up"},
		},
	})
	if strings.Contains(string(*lastBody.Load()), `"thinking"`) || strings.Contains(string(*lastBody.Load()), `"signature"`) {
		t.Fatalf("disabled reasoning still replayed cached signature: %s", *lastBody.Load())
	}
}

func assertUncachedTextTurnOmitsSignature(t *testing.T, provider *Provider, lastBody *atomic.Pointer[[]byte]) {
	t.Helper()
	_ = collectStream(t, provider, model.Request{
		Model:     "claude-opus-5-5",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "assistant", Text: "never-seen-text", Reasoning: "never-seen-reasoning"},
			{Role: "user", Text: "follow-up"},
		},
	})
	content := assistantContent(t, decodeSignatureRequest(t, *lastBody.Load()))
	if len(content) != 1 || content[0].Type != "text" {
		t.Fatalf("uncached assistant turn replayed unexpected blocks: %+v", content)
	}
}

func assertAnthropicCacheEvictsAt256(t *testing.T) {
	t.Helper()
	var requests atomic.Int64
	var body atomic.Pointer[[]byte]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body.Store(&raw)
		currentSig := "sig-sentinel-0"
		if index := requests.Add(1) - 1; index > 0 {
			currentSig = fmt.Sprintf("sig-fill-%d", index)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, textOnlyThinkingSSE("evict-"+currentSig, "reason-"+currentSig, currentSig, ""))
	}))
	defer server.Close()
	p := New(Config{BaseURL: server.URL, APIKey: testKey})
	_ = collectStream(t, p, model.Request{Model: "claude-opus-5-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "seed"}}})
	for range 256 {
		_ = collectStream(t, p, model.Request{Model: "claude-opus-5-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "fill"}}})
	}
	_ = collectStream(t, p, model.Request{
		Model:     "claude-opus-5-5",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "assistant", Text: "evict-sig-sentinel-0", Reasoning: "reason-sig-sentinel-0"},
			{Role: "user", Text: "check-evicted"},
		},
	})
	content := assistantContent(t, decodeSignatureRequest(t, *body.Load()))
	if len(content) != 1 || content[0].Type != "text" {
		t.Fatalf("evicted sentinel entry was still replayed: %+v", content)
	}
	_ = collectStream(t, p, model.Request{
		Model:     "claude-opus-5-5",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "assistant", Text: "evict-sig-fill-256", Reasoning: "reason-sig-fill-256"},
			{Role: "user", Text: "check-retained"},
		},
	})
	retained := assistantContent(t, decodeSignatureRequest(t, *body.Load()))
	if len(retained) != 2 || retained[0].Type != "thinking" || retained[0].Signature != "sig-fill-256" {
		t.Fatalf("newest entry missing after eviction: %+v", retained)
	}
}

func textOnlyThinkingSSE(text, thinking, sig1, sig2 string) string {
	return strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":5}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":%q}}`, thinking),
		``,
		fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":%q}}`, sig1),
		``,
		fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":%q}}`, sig2),
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		``,
		fmt.Sprintf(`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":%q}}`, text),
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
}
