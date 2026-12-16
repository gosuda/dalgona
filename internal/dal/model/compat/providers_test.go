package compat

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/dalgona/llm/anthropic"
	"github.com/gosuda/dalgona/llm/chatcompat"
)

func mustStreamDrain(t *testing.T, p model.Provider, req model.Request) []model.Event {
	t.Helper()
	stream, err := p.Stream(t.Context(), req)
	if err != nil {
		t.Fatalf("Stream(%s): %v", req.Model, err)
	}
	return drainStream(t, stream)
}

func mustUnmarshal[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", raw, err)
	}
	return value
}

func TestOpenRouterReasoningObjectAndGeminiToolResultWrapping(t *testing.T) {
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		captured, _ = io.ReadAll(req.Body)
		return sseChatResponse(
			`{"choices":[{"index":0,"delta":{"content":"ok"}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		), nil
	})

	req := model.Request{
		Model:     "google/gemini-3.5-flash",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "run"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "c1", Name: "bash", Args: jsontext.Value(`{}`)}}},
			{Role: "user", ToolResults: []model.ToolResult{
				{ID: "c1", Name: "bash", Output: jsontext.Value(`"line1\n{not json}"`)},
				{ID: "c2", Name: "bash", Output: jsontext.Value(`"boom"`), IsError: true},
			}},
		},
	}

	rawBackend := chatcompat.New(chatcompat.Config{BaseURL: "https://openrouter.ai/api/v1", APIKey: staticKey("k"), Client: client})
	mustStreamDrain(t, rawBackend, req)
	if _, hasObj := decodeBodyJSON(t, captured)["reasoning"]; hasObj {
		t.Fatal("negative control failed: raw chatcompat unexpectedly emitted reasoning object")
	}

	provider := NewOpenRouter(ProviderConfig{APIKey: staticKey("k"), Client: client})
	mustStreamDrain(t, provider, req)
	assertOpenRouterPayload(t, decodeBodyJSON(t, captured))
}

func assertOpenRouterPayload(t *testing.T, obj JSONObject) {
	t.Helper()
	if _, hasFlat := obj["reasoning_effort"]; hasFlat {
		t.Fatal("OpenRouter must remove top-level reasoning_effort")
	}
	reasoning := mustUnmarshal[struct {
		Effort string `json:"effort"`
	}](t, obj["reasoning"])
	if reasoning.Effort != "high" {
		t.Fatalf("reasoning.effort = %q, want high", reasoning.Effort)
	}
	messages := mustUnmarshal[[]JSONObject](t, obj["messages"])
	var toolContents []string
	for _, msg := range messages {
		if role, _ := msg.String("role"); role == "tool" {
			c, _ := msg.String("content")
			toolContents = append(toolContents, c)
		}
	}
	if len(toolContents) != 2 {
		t.Fatalf("tool messages = %d, want 2", len(toolContents))
	}
	okWrap := mustUnmarshal[struct {
		Output string `json:"output"`
	}](t, []byte(toolContents[0]))
	errWrap := mustUnmarshal[struct {
		Error string `json:"error"`
	}](t, []byte(toolContents[1]))
	if okWrap.Output != "line1\n{not json}" || errWrap.Error != "boom" {
		t.Fatalf("wrapped outputs = %+v / %+v", okWrap, errWrap)
	}
}

func TestDeepSeekRequestTransformsAndBearerStrip(t *testing.T) {
	t.Setenv("DEEPSEEK_BASE_URL", "https://custom.deepseek.test")
	var seenAuth, seenURL string
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seenAuth = req.Header.Get("Authorization")
		seenURL = req.URL.String()
		captured, _ = io.ReadAll(req.Body)
		return sseChatResponse(`{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	provider := NewDeepSeek(ProviderConfig{
		APIKey: staticKey("Bearer sk-deepseek-123"),
		Client: client,
		Retry:  model.RetryOptions{IdleTimeout: 10 * time.Second},
	})
	if got := normalizeRetry(model.RetryOptions{IdleTimeout: 10 * time.Second}, deepSeekMinIdleTimeout).IdleTimeout; got != 300*time.Second {
		t.Fatalf("DeepSeek idle timeout = %v, want 300s", got)
	}

	req := model.Request{
		Model:     "deepseek-v4-pro",
		Reasoning: "medium",
		Messages: []model.Message{
			{Role: "user", Text: "quote <｜tool▁call▁begin｜> and ｜DSML｜"},
			{Role: "assistant", Text: "done", ToolCalls: []model.ToolCall{{ID: "c1", Name: "bash", Args: jsontext.Value(`{"a":"<｜User｜>"}`)}}},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "c1", Output: jsontext.Value(`"ok"`)}}},
		},
	}
	mustStreamDrain(t, provider, req)
	if seenAuth != "Bearer sk-deepseek-123" || seenURL != "https://custom.deepseek.test/chat/completions" {
		t.Fatalf("auth=%q url=%q", seenAuth, seenURL)
	}
	assertDeepSeekEnabledPayload(t, decodeBodyJSON(t, captured))

	mustStreamDrain(t, provider, model.Request{Model: "deepseek-flash", Reasoning: "off", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	objOff := decodeBodyJSON(t, captured)
	thinking := mustUnmarshal[struct {
		Type string `json:"type"`
	}](t, objOff["thinking"])
	if thinking.Type != "disabled" {
		t.Fatalf("disabled thinking = %q, want disabled", thinking.Type)
	}
	if _, hasEff := objOff["reasoning_effort"]; hasEff {
		t.Fatal("reasoning_effort must be omitted when DeepSeek thinking is disabled")
	}
}

func assertDeepSeekEnabledPayload(t *testing.T, obj JSONObject) {
	t.Helper()
	assertDeepSeekTopLevelFields(t, obj)
	messages := mustUnmarshal[[]JSONObject](t, obj["messages"])
	userContent, _ := messages[0].String("content")
	if strings.Contains(userContent, "<｜tool▁call▁begin｜>") || strings.Contains(userContent, "｜DSML｜") {
		t.Fatalf("outbound DeepSeek special tokens were not neutralized: %q", userContent)
	}
	assistantRC, hasRC := messages[1].String("reasoning_content")
	if !hasRC || assistantRC != "" {
		t.Fatalf("assistant reasoning_content = %q (present=%v), want empty string never '.'", assistantRC, hasRC)
	}
}

func assertDeepSeekTopLevelFields(t *testing.T, obj JSONObject) {
	t.Helper()
	if _, hasChoice := obj["tool_choice"]; hasChoice {
		t.Fatal("DeepSeek must omit tool_choice")
	}
	if maxTok, ok := obj.Int("max_tokens"); !ok || maxTok != 384000 {
		t.Fatalf("max_tokens = %d (ok=%v), want 384000", maxTok, ok)
	}
	if eff, _ := obj.String("reasoning_effort"); eff != "high" {
		t.Fatalf("reasoning_effort = %q, want high", eff)
	}
	thinking := mustUnmarshal[struct {
		Type string `json:"type"`
	}](t, obj["thinking"])
	if thinking.Type != "enabled" {
		t.Fatalf("thinking.type = %q, want enabled", thinking.Type)
	}
}

func TestDeepSeekInboundMarkupAndDSMLStripping(t *testing.T) {
	client := newStubClient(func(*http.Request) (*http.Response, error) {
		return sseChatResponse(
			`{"choices":[{"index":0,"delta":{"content":"hello <｜end"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"▁of▁sentence｜> world <｜DSML｜invoke name=\"bash\">"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":" keep `+"`<｜DSML｜tool_calls>`"+`"}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","function":{"name":"bash","arguments":"{\"cmd\":\"ls</｜DSML｜parameter>\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		), nil
	})
	provider := NewDeepSeek(ProviderConfig{BaseURL: "https://ds.test", APIKey: staticKey("sk-ds"), Client: client})
	events := mustStreamDrain(t, provider, model.Request{Model: "deepseek-v4-pro", Messages: []model.Message{{Role: "user", Text: "hi"}}})

	var visibleText strings.Builder
	var gotCall *model.ToolCall
	for _, ev := range events {
		switch v := ev.(type) {
		case model.TextDelta:
			visibleText.WriteString(v.Text)
		case model.ToolCall:
			cp := v
			gotCall = &cp
		}
	}
	if strings.Contains(visibleText.String(), "<｜end▁of▁sentence｜>") || strings.Contains(visibleText.String(), "DSML｜invoke") {
		t.Fatalf("inbound DeepSeek markup leaked: %q", visibleText.String())
	}
	if !strings.Contains(visibleText.String(), "`<｜DSML｜tool_calls>`") {
		t.Fatalf("quoted code span should be preserved: %q", visibleText.String())
	}
	if gotCall == nil {
		t.Fatal("expected tool call event")
	}
	args := mustUnmarshal[struct {
		Cmd string `json:"cmd"`
	}](t, gotCall.Args)
	if args.Cmd != "ls" {
		t.Fatalf("tool call args cmd = %q, want ls", args.Cmd)
	}
}

func TestDeepSeekSplitReasoningDeltaStripping(t *testing.T) {
	client := newStubClient(func(*http.Request) (*http.Response, error) {
		return sseChatResponse(
			`{"choices":[{"index":0,"delta":{"reasoning_content":"plan <｜end"}}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"▁of▁sentence｜> next <｜DSML｜in"}}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"voke name=\"bash\"> done"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
		), nil
	})
	provider := NewDeepSeek(ProviderConfig{BaseURL: "https://ds.test", APIKey: staticKey("sk-ds"), Client: client})
	events := mustStreamDrain(t, provider, model.Request{Model: "deepseek-v4-pro", Messages: []model.Message{{Role: "user", Text: "hi"}}})

	gotReasoning := collectReasoning(events)
	if strings.Contains(gotReasoning, "<｜end▁of▁sentence｜>") || strings.Contains(gotReasoning, "DSML｜invoke") {
		t.Fatalf("split special/DSML tokens leaked in ReasoningDelta: %q", gotReasoning)
	}
	if !strings.Contains(gotReasoning, "plan") || !strings.Contains(gotReasoning, "next") || !strings.Contains(gotReasoning, "done") {
		t.Fatalf("reasoning text truncated unexpectedly: %q", gotReasoning)
	}
}

func TestDeepSeekQuotedCodeAcrossChunks(t *testing.T) {
	client := newStubClient(func(*http.Request) (*http.Response, error) {
		return sseChatResponse(
			`{"choices":[{"index":0,"delta":{"content":"inline "}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"`"+`"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"<｜DSML｜tool_calls>"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"`"+` <｜end▁of▁sentence｜> "}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"`"+`"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"``"+`\n<｜DSML｜invoke name=\"bash\">\n"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"``"+`"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"`+"`"+` <｜DSML｜invoke name=\"drop\">tail"},"finish_reason":"stop"}]}`,
		), nil
	})
	provider := NewDeepSeek(ProviderConfig{BaseURL: "https://ds.test", APIKey: staticKey("sk-ds"), Client: client})
	events := mustStreamDrain(t, provider, model.Request{Model: "deepseek-v4-pro", Messages: []model.Message{{Role: "user", Text: "hi"}}})

	var visible strings.Builder
	for _, ev := range events {
		if delta, ok := ev.(model.TextDelta); ok {
			visible.WriteString(delta.Text)
		}
	}
	got := visible.String()
	if !strings.Contains(got, "`<｜DSML｜tool_calls>`") {
		t.Fatalf("split inline code lost quoted token: %q", got)
	}
	if !strings.Contains(got, "```\n<｜DSML｜invoke name=\"bash\">\n```") {
		t.Fatalf("split fenced code lost quoted token: %q", got)
	}
	if strings.Contains(got, "<｜end▁of▁sentence｜>") || strings.Contains(got, `name="drop"`) {
		t.Fatalf("unquoted markup leaked after closing quote: %q", got)
	}
	if !strings.Contains(got, "tail") {
		t.Fatalf("trailing text after stripped markup lost: %q", got)
	}
}

func TestDeepSeekSeededCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-v4-pro"}]}`)
	}))
	defer srv.Close()

	provider := NewDeepSeek(ProviderConfig{BaseURL: srv.URL, APIKey: staticKey("sk-1")})
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatalf("DeepSeek Models: %v", err)
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	for _, want := range []string{"deepseek-v4-pro", "deepseek-flash", "deepseek-v4-flash"} {
		if !slices.Contains(ids, want) {
			t.Fatalf("DeepSeek models %v missing seeded %s", ids, want)
		}
	}
}

type openCodeObservation struct {
	path      string
	auth      string
	apiKey    string
	ocSession string
	ccSession string
}

type openCodeRouteCase struct {
	modelID  string
	wantWire Wire
	wantPath string
}

func TestOpenCodeGoFourWiresAndAnthropicXApiKeyOnly(t *testing.T) {
	t.Setenv("OPENCODE_BASE_URL", "https://go.opencode.test/inference/go")
	const setupStyleKey = "sk-ant-oat01-fake-token"

	var rawAuthHeader string
	rawAnthropic := anthropic.New(anthropic.Config{
		BaseURL: "https://go.opencode.test/inference/go/v1",
		APIKey:  staticKey(setupStyleKey),
		Client: newStubClient(func(req *http.Request) (*http.Response, error) {
			rawAuthHeader = req.Header.Get("Authorization")
			return sseAnthropicOK("raw"), nil
		}),
	})
	mustStreamDrain(t, rawAnthropic, model.Request{Model: "claude-haiku-5-5", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if rawAuthHeader == "" {
		t.Fatal("negative control failed: raw anthropic should send Authorization for sk-ant-oat01- token")
	}

	var seen openCodeObservation
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seen = openCodeObservation{
			path:      req.URL.Path,
			auth:      req.Header.Get("Authorization"),
			apiKey:    req.Header.Get("X-Api-Key"),
			ocSession: req.Header.Get("x-opencode-session"),
			ccSession: req.Header.Get("X-Claude-Code-Session-Id"),
		}
		return openCodeStubResponse(req.URL.Path), nil
	})
	provider := NewOpenCodeGo(ProviderConfig{APIKey: staticKey(setupStyleKey), Client: client, SessionID: "oc-sess-42"})
	assertOpenCodeRoute(t, provider, &seen, openCodeRouteCase{"gemini-4-argon", WireGoogle, "/inference/go/v1/models/gemini-4-argon:streamGenerateContent"})
	assertOpenCodeRoute(t, provider, &seen, openCodeRouteCase{"muse-spark-1.3-contributor", WireOpenAI, "/inference/go/v1/responses"})
	assertOpenCodeRoute(t, provider, &seen, openCodeRouteCase{"kimi-k2.7-code", WireChatCompat, "/inference/go/v1/chat/completions"})
	assertOpenCodeRoute(t, provider, &seen, openCodeRouteCase{"claude-haiku-5-5", WireAnthropic, "/inference/go/v1/messages"})
	if seen.auth != "" || seen.apiKey != setupStyleKey || seen.ccSession != "oc-sess-42" {
		t.Fatalf("Anthropic headers invalid: %+v", seen)
	}
}

func openCodeStubResponse(path string) *http.Response {
	switch {
	case strings.Contains(path, ":streamGenerateContent"):
		return sseGoogleOK("g")
	case strings.HasSuffix(path, "/messages"):
		return sseAnthropicOK("a")
	case strings.HasSuffix(path, "/responses"):
		return sseResponsesOK("r")
	default:
		return sseChatResponse(`{"choices":[{"index":0,"delta":{"content":"c"},"finish_reason":"stop"}]}`)
	}
}

func assertOpenCodeRoute(t *testing.T, provider *Router, seen *openCodeObservation, tc openCodeRouteCase) {
	t.Helper()
	if got := provider.WireFor(tc.modelID); got != tc.wantWire {
		t.Fatalf("WireFor(%s) = %s, want %s", tc.modelID, got, tc.wantWire)
	}
	mustStreamDrain(t, provider, model.Request{Model: tc.modelID, Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if seen.path != tc.wantPath || seen.ocSession != "oc-sess-42" {
		t.Fatalf("model %s got %+v, want path=%s session=oc-sess-42", tc.modelID, *seen, tc.wantPath)
	}
}

func TestCommandCodeMultiWireAndAllowlistedReasoningEffort(t *testing.T) {
	t.Setenv("COMMAND_CODE_BASE_URL", "https://cc.test/provider")
	var seenPath string
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seenPath = req.URL.Path
		captured, _ = io.ReadAll(req.Body)
		return openCodeStubResponse(req.URL.Path), nil
	})
	provider := NewCommandCode(ProviderConfig{APIKey: staticKey("cc-key"), Client: client})

	mustStreamDrain(t, provider, model.Request{Model: "claude-sonnet-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if seenPath != "/provider/v1/messages" {
		t.Fatalf("claude path = %q", seenPath)
	}

	mustStreamDrain(t, provider, model.Request{Model: "deepseek/deepseek-v4-pro", Reasoning: "low", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	rs := mustUnmarshal[struct {
		Effort string `json:"effort"`
	}](t, decodeBodyJSON(t, captured)["reasoning"])
	if seenPath != "/provider/v1/responses" || rs.Effort != "high" {
		t.Fatalf("pinned responses path=%q effort=%q", seenPath, rs.Effort)
	}

	mustStreamDrain(t, provider, model.Request{Model: "unlisted/plain-model", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if _, hasEff := decodeBodyJSON(t, captured)["reasoning_effort"]; hasEff || seenPath != "/provider/v1/chat/completions" {
		t.Fatalf("non-allowlisted model path=%q leaked reasoning_effort", seenPath)
	}

	mustStreamDrain(t, provider, model.Request{Model: "Qwen/Qwen3.8-Max", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if eff, _ := decodeBodyJSON(t, captured).String("reasoning_effort"); eff != "medium" {
		t.Fatalf("Qwen/Qwen3.8-Max effort = %q, want medium", eff)
	}
}

func TestMiniMaxAnthropicRejectsNonObjectThinkingBeforeSend(t *testing.T) {
	transport := Transport{
		TransformBody: transformMiniMaxAnthropicBody,
		Next: &stubTransport{fn: func(*http.Request) (*http.Response, error) {
			t.Fatal("non-object thinking reached the provider")
			return nil, nil
		}},
	}
	for _, tc := range []struct{ modelID, value string }{
		{"MiniMax-M4", `"private-value"`},
		{"MiniMax-M4", `null`},
		{"MiniMax-M3.1-Flash", `987654`},
		{"MiniMax-M3.1-Flash", `["private-item"]`},
		{"MiniMax-M2.7", `false`},
		{"MiniMax-M2.7", `true`},
	} {
		meta := RequestMeta{Provider: "minimax", Wire: WireAnthropic, Request: model.Request{Model: tc.modelID}}
		body := strings.NewReader(`{"system":"private-context","thinking":` + tc.value + `}`)
		req := httptest.NewRequestWithContext(WithRequestMeta(t.Context(), meta), http.MethodPost, "/v1/messages", body)
		req.Header.Set("X-Api-Key", "private-key")
		resp, err := transport.RoundTrip(req)
		if err == nil || resp != nil || !strings.Contains(err.Error(), "thinking") {
			t.Fatalf("%s: expected a local thinking error", tc.modelID)
		}
		if strings.Contains(err.Error(), "private-") || strings.Contains(err.Error(), tc.value) {
			t.Fatalf("%s: thinking error exposed request data", tc.modelID)
		}
	}
}

func TestMiniMaxAnthropicThinkingPolicy(t *testing.T) {
	type thinking struct {
		Type   string `json:"type"`
		Budget int    `json:"budget_tokens"`
	}
	for _, tc := range []struct {
		modelID, body string
		want          thinking
	}{
		{"MiniMax-M4", `{}`, thinking{Type: "adaptive"}},
		{"MiniMax-M3.1-Flash", `{"thinking":{}}`, thinking{Type: "adaptive"}},
		{"MiniMax-M2.7", `{"thinking":{"type":"disabled"}}`, thinking{Type: "adaptive"}},
		{"MiniMax-M4", `{"thinking":{"type":"enabled","budget_tokens":2048}}`, thinking{Type: "enabled", Budget: 2048}},
		{"MiniMax-M3", `{"thinking":{"type":"disabled"}}`, thinking{Type: "disabled"}},
	} {
		meta := RequestMeta{Provider: "minimax", Wire: WireAnthropic, Request: model.Request{Model: tc.modelID}}
		raw, err := transformMiniMaxAnthropicBody([]byte(tc.body), nil, meta)
		if err != nil {
			t.Fatalf("%s: %v", tc.modelID, err)
		}
		if got := mustUnmarshal[thinking](t, decodeBodyJSON(t, raw)["thinking"]); got != tc.want {
			t.Fatalf("%s: thinking = %+v, want %+v", tc.modelID, got, tc.want)
		}
	}
	meta := RequestMeta{Provider: "minimax", Wire: WireAnthropic, Request: model.Request{Model: "MiniMax-M3"}}
	raw, err := transformMiniMaxAnthropicBody([]byte(`{"thinking":null}`), nil, meta)
	if err != nil || decodeBodyJSON(t, raw)["thinking"].Kind() != 'n' {
		t.Fatal("optional thinking must preserve explicit null")
	}
}

func TestMiniMaxAnthropicGuardsAndLegacyLightningDedup(t *testing.T) {
	t.Setenv("MINIMAX_BASE_URL", "https://api.minimaxi.com/anthropic")
	var seenURL string
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seenURL = req.URL.String()
		captured, _ = io.ReadAll(req.Body)
		if strings.HasSuffix(req.URL.Path, "/messages") {
			return sseAnthropicOK("m4"), nil
		}
		return sseChatResponse(
			`{"choices":[{"index":0,"delta":{"reasoning_content":"Think 1"}}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"Think 1 -> 2"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"Done"}}]}`,
			`{"choices":[{"index":0,"delta":{"reasoning_content":"Think 1 -> 2"},"finish_reason":"stop"}]}`,
		), nil
	})
	provider := NewMiniMax(ProviderConfig{APIKey: staticKey("mm-key"), Client: client})

	mustStreamDrain(t, provider, model.Request{Model: "MiniMax-M4", Reasoning: "none", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	assertMiniMaxM4Payload(t, seenURL, decodeBodyJSON(t, captured))

	events := mustStreamDrain(t, provider, model.Request{Model: "MiniMax-M2.5-lightning", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if seenURL != "https://api.minimaxi.com/v1/chat/completions" {
		t.Fatalf("lightning URL = %q", seenURL)
	}
	if got := collectReasoning(events); got != "Think 1 -> 2" {
		t.Fatalf("lightning deduped reasoning = %q, want Think 1 -> 2", got)
	}
}

func assertMiniMaxM4Payload(t *testing.T, seenURL string, m4Obj JSONObject) {
	t.Helper()
	thinking := mustUnmarshal[struct {
		Type string `json:"type"`
	}](t, m4Obj["thinking"])
	if seenURL != "https://api.minimaxi.com/anthropic/v1/messages" || thinking.Type == "disabled" || thinking.Type == "" {
		t.Fatalf("MiniMax-M4 url=%q thinking=%+v", seenURL, thinking)
	}
	if maxTok, ok := m4Obj.Int("max_tokens"); !ok || maxTok != 262144 {
		t.Fatalf("MiniMax-M4 max_tokens = %d, want 262144", maxTok)
	}
}

func collectReasoning(events []model.Event) string {
	var b strings.Builder
	for _, ev := range events {
		if rd, ok := ev.(model.ReasoningDelta); ok {
			b.WriteString(rd.Text)
		}
	}
	return b.String()
}

func TestQwenEnvEndpointInference(t *testing.T) {
	cases := []struct {
		envKey string
		envVal string
		want   string
	}{
		{"ALIBABA_TOKEN_PLAN_API_KEY", "sk-intl", DefaultQwenIntlBaseURL},
		{"BAILIAN_TOKEN_PLAN_API_KEY", "sk-cn", DefaultQwenCNBaseURL},
		{"DASHSCOPE_API_KEY", "sk-ds", DefaultQwenDashScopeIntlBaseURL},
		{"QWEN_BASE_URL", "https://override.qwen.test/v1/", "https://override.qwen.test/v1"},
	}
	for _, tc := range cases {
		got := ResolveQwenBaseURL("", func(k string) string {
			if k == tc.envKey {
				return tc.envVal
			}
			return ""
		})
		if got != tc.want {
			t.Fatalf("ResolveQwenBaseURL(%s) = %q, want %q", tc.envKey, got, tc.want)
		}
	}
}

func TestQwenThinkingDialectsAndReasoningReplay(t *testing.T) {
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		captured, _ = io.ReadAll(req.Body)
		return sseChatResponse(`{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	provider := NewQwen(ProviderConfig{BaseURL: "https://qwen.test/v1", APIKey: staticKey("q-key"), Client: client})

	mustStreamDrain(t, provider, model.Request{
		Model:     "qwen4-max",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "q"},
			{Role: "assistant", Text: "a", Reasoning: "prior chain"},
			{Role: "user", Text: "follow-up"},
		},
	})
	obj := decodeBodyJSON(t, captured)
	if string(obj["enable_thinking"]) != "true" {
		t.Fatalf("qwen4-max enable_thinking = %s, want true", obj["enable_thinking"])
	}
	if eff, _ := obj.String("reasoning_effort"); eff != "high" {
		t.Fatalf("qwen4-max reasoning_effort = %q, want high", eff)
	}
	msgs := mustUnmarshal[[]JSONObject](t, obj["messages"])
	if rc, _ := msgs[1].String("reasoning_content"); rc != "prior chain" {
		t.Fatalf("replayed reasoning_content = %q, want prior chain", rc)
	}

	mustStreamDrain(t, provider, model.Request{Model: "qwen3.7-plus", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "q"}}})
	obj2 := decodeBodyJSON(t, captured)
	if string(obj2["enable_thinking"]) != "true" {
		t.Fatalf("qwen3.7-plus enable_thinking = %s, want true", obj2["enable_thinking"])
	}
	if _, hasEff := obj2["reasoning_effort"]; hasEff {
		t.Fatal("qwen3.7-plus must omit reasoning_effort")
	}
}

func TestKimiAndMoonshotKeyIsolation(t *testing.T) {
	t.Setenv("KIMI_API_KEY", "")
	t.Setenv("MOONSHOT_API_KEY", "sk-moonshot-only")
	if _, err := NewKimi(ProviderConfig{}).Models(t.Context()); err == nil || !strings.Contains(err.Error(), "KIMI_API_KEY") {
		t.Fatalf("Kimi must reject MOONSHOT_API_KEY only env, got err=%v", err)
	}

	t.Setenv("KIMI_API_KEY", "sk-kimi-only")
	t.Setenv("MOONSHOT_API_KEY", "")
	if _, err := NewMoonshot(ProviderConfig{}).Models(t.Context()); err == nil || !strings.Contains(err.Error(), "MOONSHOT_API_KEY") {
		t.Fatalf("Moonshot must reject KIMI_API_KEY only env, got err=%v", err)
	}
}

func TestKimiHeadersCacheKeyAndMoonshotOutputCap(t *testing.T) {
	var seenHeaders http.Header
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seenHeaders = req.Header.Clone()
		captured, _ = io.ReadAll(req.Body)
		return sseChatResponse(`{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	kimi := NewKimi(ProviderConfig{APIKey: staticKey("sk-kimi"), Client: client, SessionID: "kimi-sess-7"})
	mustStreamDrain(t, kimi, model.Request{
		Model:     "kimi-for-coding",
		Reasoning: "high",
		Messages:  []model.Message{{Role: "user", Text: "inspect", Images: []model.Image{{Mime: "image/png", Data: []byte{1, 2, 3}}}}},
	})
	if !strings.HasPrefix(seenHeaders.Get("User-Agent"), "KimiCLI/") || seenHeaders.Get("X-Msh-Platform") != "kimi_cli" || seenHeaders.Get("X-Msh-Device-Id") == "" {
		t.Fatalf("missing KimiCLI/X-Msh-* headers: %+v", seenHeaders)
	}
	if pck, _ := decodeBodyJSON(t, captured).String("prompt_cache_key"); pck != "kimi-sess-7" {
		t.Fatalf("prompt_cache_key = %q, want kimi-sess-7", pck)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"kimi-k3","context_length":1048576,"top_provider":{"max_completion_tokens":1048576}}]}`)
	}))
	defer srv.Close()
	models, err := NewMoonshot(ProviderConfig{BaseURL: srv.URL, APIKey: staticKey("sk-ms")}).Models(t.Context())
	if err != nil {
		t.Fatalf("Moonshot Models: %v", err)
	}
	for _, m := range models {
		if m.ID == "kimi-k3" && m.MaxOutput != 131072 {
			t.Fatalf("Moonshot kimi-k3 MaxOutput = %d, want 131072 cap", m.MaxOutput)
		}
	}
}

func TestOpenAIWrapperFiltersNonChatModelsAndAttachesEffortLadders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[
			{"id":"gpt-5.6-sol"},{"id":"gpt-5.5"},{"id":"o3"},{"id":"gpt-4o"},
			{"id":"text-embedding-3-small"},{"id":"whisper-1"},{"id":"tts-1"},
			{"id":"dall-e-3"},{"id":"omni-moderation-latest"},{"id":"gpt-realtime-2.1"},{"id":"sora-2"}
		]}`)
	}))
	defer srv.Close()

	models, err := NewOpenAI(ProviderConfig{BaseURL: srv.URL, APIKey: staticKey("sk-oa")}).Models(t.Context())
	if err != nil {
		t.Fatalf("OpenAI Models: %v", err)
	}
	byID := make(map[string]model.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	for _, blocked := range []string{"text-embedding-3-small", "whisper-1", "tts-1", "dall-e-3", "omni-moderation-latest", "gpt-realtime-2.1", "sora-2"} {
		if _, found := byID[blocked]; found {
			t.Fatalf("non-chat model %s was not filtered out", blocked)
		}
	}
	if !slices.Equal(byID["gpt-5.6-sol"].Efforts, []string{"low", "medium", "high", "xhigh", "max"}) ||
		!slices.Equal(byID["gpt-5.5"].Efforts, []string{"low", "medium", "high", "xhigh"}) ||
		!slices.Equal(byID["o3"].Efforts, []string{"low", "medium", "high"}) ||
		len(byID["gpt-4o"].Efforts) != 0 {
		t.Fatalf("unexpected OpenAI effort ladders: %+v", byID)
	}
}

func TestXAIOAuthJWTHostPinRejectionAndAPIKeyOverride(t *testing.T) {
	jwtToken := makeFakeJWT(t, `{"sub":"user-1"}`)
	for _, badURL := range []string{
		"https://evil.example.com/v1",
		"http://api.x.ai/v1",
		"https://x.ai.evil.com/v1",
		"https://x.ai/v1",
	} {
		networkHit := false
		client := newStubClient(func(*http.Request) (*http.Response, error) {
			networkHit = true
			return sseResponsesOK("should-not-happen"), nil
		})
		provider := NewXAI(ProviderConfig{BaseURL: badURL, APIKey: staticKey(jwtToken), Client: client})
		if _, err := provider.Stream(t.Context(), model.Request{Model: "grok-4.6", Messages: []model.Message{{Role: "user", Text: "hi"}}}); err == nil {
			t.Fatalf("OAuth JWT allowed unpinned host %s", badURL)
		}
		if _, err := provider.Models(t.Context()); err == nil {
			t.Fatalf("OAuth JWT Models allowed unpinned host %s", badURL)
		}
		if networkHit {
			t.Fatalf("network transport was hit for rejected xAI host %s", badURL)
		}
	}

	okClient := newStubClient(func(*http.Request) (*http.Response, error) {
		return sseResponsesOK("ok"), nil
	})
	apiKeyCustom := NewXAI(ProviderConfig{BaseURL: "https://proxy.example.test/v1", APIKey: staticKey("xai-api-key-123"), Client: okClient})
	mustStreamDrain(t, apiKeyCustom, model.Request{Model: "grok-4.6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
}

func TestXAICustomToolsDialLessStrippingAndNonChatFiltering(t *testing.T) {
	jwtToken := makeFakeJWT(t, `{"sub":"user-1"}`)
	var seenConvID string
	var captured []byte
	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		seenConvID = req.Header.Get("x-grok-conv-id")
		if req.Body != nil {
			captured, _ = io.ReadAll(req.Body)
		}
		if req.Method == http.MethodGet {
			return xaiModelsStubResponse(), nil
		}
		return sseResponsesOK("ok"), nil
	})

	provider := NewXAI(ProviderConfig{BaseURL: "https://api.x.ai/v1", APIKey: staticKey(jwtToken), Client: client, SessionID: "grok-conv-9"})
	mustStreamDrain(t, provider, model.Request{
		Model:     "grok-4.6",
		Reasoning: "high",
		Tools:     []model.Tool{{Name: "patch", Freeform: true}},
		Messages:  []model.Message{{Role: "user", Text: "edit"}},
	})
	if seenConvID != "grok-conv-9" {
		t.Fatalf("x-grok-conv-id = %q, want grok-conv-9", seenConvID)
	}
	assertXAIGrok46Payload(t, decodeBodyJSON(t, captured))

	for _, dialLess := range []string{"grok-build-0.1", "grok-code-fast-1", "grok-4.20-0309-reasoning"} {
		mustStreamDrain(t, provider, model.Request{Model: dialLess, Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
		if _, hasReasoning := decodeBodyJSON(t, captured)["reasoning"]; hasReasoning {
			t.Fatalf("dial-less model %s leaked reasoning field", dialLess)
		}
	}

	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatalf("xAI Models: %v", err)
	}
	assertXAIModelsFiltered(t, models)
}

func xaiModelsStubResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"grok-4.6"},{"id":"grok-build-0.1"},{"id":"grok-code-fast-1"},
			{"id":"grok-4.20-0309-reasoning"},{"id":"grok-imagine-image"},{"id":"grok-tts"}
		]}`)),
	}
}

func assertXAIGrok46Payload(t *testing.T, obj JSONObject) {
	t.Helper()
	tools := mustUnmarshal[[]JSONObject](t, obj["tools"])
	if len(tools) != 1 {
		t.Fatalf("tools = %s", obj["tools"])
	}
	if kind, _ := tools[0].String("type"); kind != "function" {
		t.Fatalf("DisableCustomTools failed: tool type = %q, want function", kind)
	}
	reasoningObj := decodeBodyJSON(t, obj["reasoning"])
	if _, hasSummary := reasoningObj["summary"]; hasSummary {
		t.Fatalf("OmitReasoningSummary failed: reasoning = %s", obj["reasoning"])
	}
	if rawJSONString(reasoningObj["effort"]) != "high" {
		t.Fatalf("grok-4.6 effort = %s, want high", reasoningObj["effort"])
	}
}

func assertXAIModelsFiltered(t *testing.T, models []model.Model) {
	t.Helper()
	byID := make(map[string]model.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	if _, found := byID["grok-imagine-image"]; found {
		t.Fatal("grok-imagine-image should be filtered out")
	}
	if _, found := byID["grok-tts"]; found {
		t.Fatal("grok-tts should be filtered out")
	}
	if len(byID["grok-build-0.1"].Efforts) != 0 || len(byID["grok-code-fast-1"].Efforts) != 0 || len(byID["grok-4.20-0309-reasoning"].Efforts) != 0 {
		t.Fatalf("dial-less models must expose empty Efforts: %+v", byID)
	}
	if !slices.Equal(byID["grok-4.6"].Efforts, []string{"minimal", "low", "medium", "high", "xhigh"}) {
		t.Fatalf("grok-4.6 efforts = %v", byID["grok-4.6"].Efforts)
	}
}
