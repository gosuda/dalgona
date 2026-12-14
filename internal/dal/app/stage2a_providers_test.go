package app

import (
	"bytes"
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
	"github.com/gosuda/dalgona/internal/dal/model/compat"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	"github.com/gosuda/dalgona/internal/dal/model/musecode"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestAllowlistExhaustionETAAndNoOpenAIFallthrough(t *testing.T) {
	clearProviderKeys(t)
	var listedHits, unlistedHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/listed/") {
			listedHits.Add(1)
			w.Header().Set("Retry-After", "45")
			http.Error(w, `{"error":{"type":"rate_limit_error","message":"busy"}}`, http.StatusTooManyRequests)
			return
		}
		unlistedHits.Add(1)
		http.Error(w, "unlisted should never be called", http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.AddSlot("listed", auth.Credential{Type: "api_key", Key: "sk-listed"})
	_ = store.AddSlot("rogue", auth.Credential{Type: "api_key", Key: "sk-rogue"})

	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{
		Home:               home,
		Preset:             "allowlist",
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"listed": {Wire: config.WireOpenAIResponses, BaseURL: srv.URL + "/listed"},
		},
		Presets: map[string]config.PresetSpec{
			"allowlist": {Name: "allowlist", Default: "listed/m1", Fallbacks: []string{"rogue/m2"}},
		},
	}

	fp := &fallbackProvider{id: "listed", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	if _, err := fp.buildLeasedProviderWithRetry("rogue", pool.Lease{Bearer: "sk-rogue"}, model.DefaultRetryOptions(), "s1"); !errors.Is(err, fallback.ErrUnlistedProvider) {
		t.Fatalf("leased unlisted build = %v, want ErrUnlistedProvider", err)
	}

	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := reg.Stream(t.Context(), "listed", model.Request{Model: "m1", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	gotErr := drainStreamError(t, stream)
	assertExhaustedAllowlistError(t, gotErr, listedHits.Load(), unlistedHits.Load())
}

func drainStreamError(t *testing.T, stream model.Stream) model.Error {
	t.Helper()
	var got model.Error
	found := false
	for ev := range stream.Events() {
		if e, ok := ev.(model.Error); ok {
			got = e
			found = true
		}
	}
	if !found {
		t.Fatal("expected terminal model.Error from stream")
	}
	return got
}

func assertExhaustedAllowlistError(t *testing.T, got model.Error, listedHits, unlistedHits int32) {
	t.Helper()
	if listedHits != 1 || unlistedHits != 0 {
		t.Fatalf("hits listed=%d unlisted=%d, want 1 and 0", listedHits, unlistedHits)
	}
	if !errors.Is(got.Err, fallback.ErrUnlistedProvider) {
		t.Fatalf("error = %v, want ErrUnlistedProvider in chain", got.Err)
	}
	msg := got.Err.Error()
	if !strings.Contains(msg, "next provider ready: listed in 45s") || !strings.Contains(msg, "dal login listed --add or /preset") {
		t.Fatalf("exhausted message missing ETA or recovery command: %q", msg)
	}
}

func fakeJWT(sub string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	pay := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + sub + `"}`))
	return hdr + "." + pay + ".sig"
}

type xaiServerCapture struct {
	hits       atomic.Int32
	seenConvID string
	seenBody   []byte
}

func newXAITestServer(t *testing.T) (*httptest.Server, *xaiServerCapture) {
	t.Helper()
	cap := &xaiServerCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.hits.Add(1)
		cap.seenConvID = r.Header.Get("x-grok-conv-id")
		if r.URL.Path == "/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"grok-4.6"},{"id":"grok-imagine-image"}]}`)
			return
		}
		cap.seenBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"grok-ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestXAIOAuthIsolationAndDisableCustomToolsSymmetric(t *testing.T) {
	clearProviderKeys(t)
	srv, cap := newXAITestServer(t)
	t.Setenv("XAI_BASE_URL", srv.URL)

	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.SetCredential("xai", auth.Credential{Type: "oauth", Access: fakeJWT("sub-1")})
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}

	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertXAIHostPinRejectsJWT(t, reg, &cap.hits)

	_ = store.SetAPIKey("xai", "xai-api-secret")
	primaryProv, _ := reg.Provider("xai")
	assertXAIAPIWire(t, primaryProv, cap)

	fp := &fallbackProvider{id: "xai", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	leasedProv, err := fp.buildLeasedProviderWithRetry("xai", pool.Lease{Bearer: "xai-api-secret"}, model.DefaultRetryOptions(), "sess-xai-1")
	if err != nil {
		t.Fatal(err)
	}
	assertXAIAPIWire(t, leasedProv, cap)
}

func assertXAIHostPinRejectsJWT(t *testing.T, reg *model.Registry, hits *atomic.Int32) {
	t.Helper()
	stream, err := reg.Stream(t.Context(), "xai", model.Request{Model: "grok-4.6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err == nil {
		err = drainStreamError(t, stream).Err
	}
	if hits.Load() != 0 || err == nil || !strings.Contains(err.Error(), "host pin") {
		t.Fatalf("OAuth JWT hit non-x.ai host or missing pin error: hits=%d err=%v", hits.Load(), err)
	}
}

func assertXAIAPIWire(t *testing.T, provider model.Provider, cap *xaiServerCapture) {
	t.Helper()
	listed, listErr := provider.Models(t.Context())
	if listErr != nil || len(listed) != 1 || listed[0].ID != "grok-4.6" {
		t.Fatalf("xai Models = %+v, err=%v", listed, listErr)
	}
	req := model.Request{
		Model:     "grok-4.6",
		Reasoning: "high",
		Messages:  []model.Message{{Role: "user", Text: "patch"}},
		Tools:     []model.Tool{{Name: "apply_patch", Freeform: true}},
	}
	text := collectProviderStreamText(t, compat.WithSessionID(t.Context(), "sess-xai-1"), provider, req)
	if text != "grok-ok" || cap.seenConvID != "sess-xai-1" {
		t.Fatalf("text=%q convID=%q", text, cap.seenConvID)
	}
	assertXAIRequestPayload(t, cap.seenBody)
}

func assertXAIRequestPayload(t *testing.T, raw []byte) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal xai body: %v", err)
	}
	tools, _ := payload["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v, want 1 function tool", payload["tools"])
	}
	toolObj, _ := tools[0].(map[string]any)
	if toolObj["type"] != "function" {
		t.Fatalf("xai custom tool not disabled: tool = %v", toolObj)
	}
	if reasoning, ok := payload["reasoning"].(map[string]any); ok {
		if _, hasSummary := reasoning["summary"]; hasSummary {
			t.Fatalf("xai reasoning.summary not omitted: %v", reasoning)
		}
	}
}

func collectProviderStreamText(t *testing.T, ctx context.Context, provider model.Provider, req model.Request) string {
	t.Helper()
	stream, err := provider.Stream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for ev := range stream.Events() {
		switch e := ev.(type) {
		case model.TextDelta:
			b.WriteString(e.Text)
		case model.Error:
			t.Fatalf("stream error: %v", e.Err)
		}
	}
	return b.String()
}

type museCodeCapture struct {
	toolNames  []string
	toolChoice bool
}

func newMuseCodeTestServer(t *testing.T) (*httptest.Server, *museCodeCapture) {
	t.Helper()
	cap := &museCodeCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		cap.toolNames, cap.toolChoice = extractMusePayloadTools(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ""+
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"_read\"}}\n\n"+
			"data: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":0,\"delta\":\"{\\\"path\\\":\\\"a.go\\\"}\"}\n\n"+
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"_read\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}\n\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func extractMusePayloadTools(raw []byte) ([]string, bool) {
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	_, hasToolChoice := payload["tool_choice"]
	var names []string
	tools, _ := payload["tools"].([]any)
	for _, item := range tools {
		if obj, ok := item.(map[string]any); ok {
			if name, ok := obj["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return names, hasToolChoice
}

func TestMuseCodePrefixingSymmetric(t *testing.T) {
	clearProviderKeys(t)
	srv, cap := newMuseCodeTestServer(t)

	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.SetAPIKey("muse-code", "muse-key-1")
	creds := newCredentials(store, config.ProductDal, nil)
	creds.baseURLs = map[string]string{"muse-code": srv.URL}
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}

	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	primaryProv, _ := reg.Provider("muse-code")
	assertMuseWire(t, primaryProv, cap)

	fp := &fallbackProvider{id: "muse-code", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	leasedProv, err := fp.buildLeasedProviderWithRetry("muse-code", pool.Lease{Bearer: "muse-key-1"}, model.DefaultRetryOptions(), "s-muse")
	if err != nil {
		t.Fatal(err)
	}
	assertMuseWire(t, leasedProv, cap)
}

func assertMuseWire(t *testing.T, provider model.Provider, cap *museCodeCapture) {
	t.Helper()
	if _, ok := provider.(*musecode.Provider); !ok {
		t.Fatalf("provider = %T, want *musecode.Provider", provider)
	}
	stream, err := provider.Stream(t.Context(), model.Request{
		Model:    "muse-spark-1.3",
		Messages: []model.Message{{Role: "user", Text: "read"}},
		Tools:    []model.Tool{{Name: "read", Parameters: []byte(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for ev := range stream.Events() {
		if tc, ok := ev.(model.ToolCall); ok {
			calls = append(calls, tc.Name)
		}
	}
	if !slices.Equal(cap.toolNames, []string{"_read"}) || cap.toolChoice || !slices.Equal(calls, []string{"read"}) {
		t.Fatalf("outbound=%v toolChoice=%v inbound=%v", cap.toolNames, cap.toolChoice, calls)
	}
}

func TestChatAdaptersExcludeDecisionOnlyProvidersAndSupportLeases(t *testing.T) {
	clearProviderKeys(t)
	home := t.TempDir()
	store := loadStore(t, home)
	for _, id := range auth.Providers() {
		_ = store.SetCredential(id, auth.Credential{Type: "api_key", Key: "tok-" + id})
	}
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	fp := &fallbackProvider{id: "openai", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	for _, id := range auth.Providers() {
		if vendor, _ := decide.LookupVendor(id); vendor.DecisionsOnly {
			if _, ok := reg.Provider(id); ok {
				t.Fatalf("decision-only provider %s offered for chat", id)
			}
			continue
		}
		if _, ok := reg.Provider(id); !ok {
			t.Fatalf("primary registry missing %s", id)
		}
		if _, leaseErr := fp.buildLeasedProviderWithRetry(id, pool.Lease{Bearer: "tok-" + id}, model.DefaultRetryOptions(), "s-19"); leaseErr != nil {
			t.Fatalf("leased build %s failed: %v", id, leaseErr)
		}
	}
	assertTier2OpenAIAndDeepSeekAndQwen(t, creds, cfg)
}

func TestDecisionOnlyCredentialsCannotEnterChatPresets(t *testing.T) {
	clearProviderKeys(t)
	store := loadStore(t, t.TempDir())
	for _, id := range []string{"typesafe", "subq", "liquid", "nace", "inception", "perplexity", "baseten", "cloudflare-workers-ai"} {
		if err := store.SetCredential(id, auth.Credential{Type: "api_key", Key: "stored-test-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, preset := range config.BuiltinPresets(auth.AuthenticatedProviders(store)...) {
		for _, role := range preset.Roles {
			requireChatRole(t, role.Model)
			for _, id := range role.Fallbacks {
				requireChatRole(t, id)
			}
		}
	}
}

func requireChatRole(t *testing.T, id string) {
	t.Helper()
	provider, _, _ := strings.Cut(id, "/")
	if !slices.Contains([]string{"anthropic", "openai", "google"}, provider) {
		t.Fatalf("decision credential selected a chat model: %s", id)
	}
}

func assertTier2OpenAIAndDeepSeekAndQwen(t *testing.T, creds *credentials, cfg config.Config) {
	t.Helper()
	srv := newTier2CompatServer(t)
	t.Setenv("OPENAI_BASE_URL", srv.URL)
	t.Setenv("DEEPSEEK_BASE_URL", srv.URL)

	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	oai, _ := reg.Provider("openai")
	models, err := oai.Models(t.Context())
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5.6-sol" || len(models[0].Efforts) == 0 {
		t.Fatalf("openai filtered/enriched models = %+v, err=%v", models, err)
	}

	ds, _ := reg.Provider("deepseek")
	if got := collectProviderStreamText(t, t.Context(), ds, model.Request{Model: "deepseek-v4-pro", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}}); got != "ds-ok" {
		t.Fatalf("deepseek stream = %q, want ds-ok", got)
	}

	got := compat.ResolveQwenBaseURL("", func(k string) string {
		if k == "BAILIAN_TOKEN_PLAN_API_KEY" {
			return "sk-cn"
		}
		return ""
	})
	if got != compat.DefaultQwenCNBaseURL {
		t.Fatalf("qwen cn endpoint = %q, want %q", got, compat.DefaultQwenCNBaseURL)
	}
}

func newTier2CompatServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-5.6-sol"},{"id":"whisper-1"},{"id":"text-embedding-3-small"}]}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		delta := "ok"
		if strings.Contains(string(raw), `"thinking":{"type":"enabled"}`) {
			delta = "ds-ok"
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\""+delta+"\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTier1SameModelAlternatesWildcardAndCanonicalHost(t *testing.T) {
	clearProviderKeys(t)
	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.SetAPIKey("anthropic", "sk-ant")
	_ = store.SetAPIKey("openrouter", "sk-or")
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()

	cfg := config.Config{
		Home:   home,
		Preset: "wild",
		Presets: map[string]config.PresetSpec{
			"wild": {Name: "wild", Default: "anthropic/claude-opus-5-5", Fallbacks: []string{"bedrock-custom/*"}},
		},
	}
	fp := &fallbackProvider{id: "anthropic", cfg: cfg, creds: creds}
	plan := fp.buildPlan(t.Context(), cfg, "claude-opus-5-5")
	if len(plan.SameModelAlternates) != 2 {
		t.Fatalf("SameModelAlternates = %+v, want wildcard + openrouter", plan.SameModelAlternates)
	}
	if plan.SameModelAlternates[0].Selector() != "bedrock-custom/claude-opus-5-5" ||
		plan.SameModelAlternates[1].Selector() != "openrouter/anthropic/claude-opus-5-5" {
		t.Fatalf("unexpected SameModelAlternates = %+v", plan.SameModelAlternates)
	}
	if len(plan.FallbackChain) != 0 {
		t.Fatalf("wildcard leaked into FallbackChain = %+v", plan.FallbackChain)
	}
}

func TestCLILoginAPIKeyDashEmptyAddLogoutSlotAndShadowing(t *testing.T) {
	clearProviderKeys(t)
	home := t.TempDir()
	assertCLIEmptyKeyRejected(t, home)
	assertCLIDevinPipedKey(t, home)
	assertCLIShadowingAndMultiSlot(t, home)
	assertCLILogoutSlot(t, home)
}

func assertCLIEmptyKeyRejected(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"login", "openai", "--api-key", ""}); code != 1 || !strings.Contains(stderr.String(), "must not be empty") {
		t.Fatalf("empty --api-key exit=%d stderr=%q", code, stderr.String())
	}
}

func assertCLIDevinPipedKey(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdin: strings.NewReader("sk-piped-1\n"), Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"login", "devin", "--api-key", "-"}); code != 0 {
		t.Fatalf("devin --api-key - exit=%d stderr=%q", code, stderr.String())
	}
	if got := apiKeyIn(t, home, "devin"); got != "sk-piped-1" {
		t.Fatalf("devin key = %q, want sk-piped-1", got)
	}
}

func assertCLIShadowingAndMultiSlot(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	t.Setenv("OPENAI_API_KEY", "sk-env-shadow")
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdin: strings.NewReader("sk-slot-1\n"), Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"login", "openai", "--api-key", "-"}); code != 0 {
		t.Fatalf("openai --api-key - exit=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "OPENAI_API_KEY") || !strings.Contains(stderr.String(), "shadows") {
		t.Fatalf("missing env-shadowing notice in stderr=%q", stderr.String())
	}
	if code := RunCLI(t.Context(), env, []string{"login", "openai", "--api-key", "sk-slot-2", "--add"}); code != 0 {
		t.Fatalf("openai --add exit=%d stderr=%q", code, stderr.String())
	}
	assertStoredSlotKeys(t, home, "openai", "sk-slot-1", "sk-slot-2")
}

func assertCLILogoutSlot(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"logout", "openai", "--slot", "0"}); code != 0 {
		t.Fatalf("logout --slot 0 exit=%d stderr=%q", code, stderr.String())
	}
	assertStoredSlotKeys(t, home, "openai", "sk-slot-2")
	if code := RunCLI(t.Context(), env, []string{"logout", "openai", "--slot", "5"}); code != 1 {
		t.Fatalf("out-of-range logout --slot 5 exit=%d, want 1", code)
	}
}

func assertStoredSlotKeys(t *testing.T, home, provider string, want ...string) {
	t.Helper()
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	slots, err := store.StoredSlots(t.Context(), provider)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != len(want) {
		t.Fatalf("slots for %s = %+v, want keys %v", provider, slots, want)
	}
	for i, key := range want {
		if slots[i].Key != key {
			t.Fatalf("slot[%d].Key = %q, want %q", i, slots[i].Key, key)
		}
	}
}

func writeFakeClaudeCLI(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	fakeClaude := `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "auth" && "${2:-}" == "login" ]]; then
  echo "Login successful."
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "status" ]]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"sub@example.com","orgId":"org-sub","orgName":"SubOrg","subscriptionType":"max"}'
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "logout" ]]; then
  exit 0
fi
cat >/dev/null
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"claudesub-ok"}}}'
echo '{"type":"result","subtype":"success","is_error":false,"usage":{"input_tokens":5,"output_tokens":3}}'
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(fakeClaude), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
}

func TestClaudeSubSignInAndDispatchSymmetric(t *testing.T) {
	clearProviderKeys(t)
	writeFakeClaudeCLI(t)

	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"login", "claudesub"}); code != 0 {
		t.Fatalf("login claudesub exit=%d stderr=%q", code, stderr.String())
	}
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := store.Token(t.Context(), "anthropic")
	if err != nil || !isClaudeSubCredential(cred) || cred.Email != "sub@example.com" {
		t.Fatalf("stored anthropic claudesub cred = %+v, err=%v", cred, err)
	}
	assertClaudeSubStreams(t, home, store, cred)
	if code := RunCLI(t.Context(), env, []string{"logout", "anthropic"}); code != 0 {
		t.Fatalf("logout anthropic exit=%d stderr=%q", code, stderr.String())
	}
}

func assertClaudeSubStreams(t *testing.T, home string, store *auth.Store, cred auth.Credential) {
	t.Helper()
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: 5 * time.Second, StreamIdleTimeout: 5 * time.Second}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	primaryProv, _ := reg.Provider("anthropic")
	req := model.Request{Model: "claude-sonnet-4-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}
	if got := collectProviderStreamText(t, t.Context(), primaryProv, req); got != "claudesub-ok" {
		t.Fatalf("primary claudesub stream = %q, want claudesub-ok", got)
	}
	fp := &fallbackProvider{id: "anthropic", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	leasedProv, err := fp.buildLeasedProviderWithRetry("anthropic", pool.Lease{Credential: cred, Bearer: cred.Access}, model.DefaultRetryOptions(), "s-sub")
	if err != nil {
		t.Fatal(err)
	}
	if got := collectProviderStreamText(t, t.Context(), leasedProv, req); got != "claudesub-ok" {
		t.Fatalf("leased claudesub stream = %q, want claudesub-ok", got)
	}
}

func TestPlanRemoteLoginCoversAllDeviceCodeAndCursorProviders(t *testing.T) {
	env := CLIEnv{Product: config.ProductDalgona, Remote: "box", Stdin: strings.NewReader("sk-rem\n"), Stdout: io.Discard}
	assertRemoteDevicePlans(t, env, []string{"chatgpt", "muse-code", "xai", "kimi", "copilot"})
	cursorPlan, err := env.planRemoteLogin(loginRequest{provider: "cursor"})
	if err != nil || cursorPlan.flow != rpc.AuthFlowCursorDeepLink || cursorPlan.mode != "" {
		t.Fatalf("planRemoteLogin(cursor) = %+v, err=%v", cursorPlan, err)
	}
	devinPlan, err := env.planRemoteLogin(loginRequest{provider: "devin", hasAPIKey: true, apiKey: "dev-k"})
	if err != nil || devinPlan.flow != rpc.AuthFlowAPIKey || devinPlan.apiKey != "dev-k" {
		t.Fatalf("planRemoteLogin(devin --api-key) = %+v, err=%v", devinPlan, err)
	}
	if _, err := env.planRemoteLogin(loginRequest{provider: "claudesub"}); err == nil || !strings.Contains(err.Error(), "--copy-auth") {
		t.Fatalf("planRemoteLogin(claudesub) = %v, want --copy-auth guidance", err)
	}
}

func assertRemoteDevicePlans(t *testing.T, env CLIEnv, providers []string) {
	t.Helper()
	for _, provider := range providers {
		plan, err := env.planRemoteLogin(loginRequest{provider: provider})
		if err != nil || plan.flow != rpc.AuthFlowDeviceCode || plan.mode != rpc.AuthCallbackDevice {
			t.Fatalf("planRemoteLogin(%s) = %+v, err=%v", provider, plan, err)
		}
	}
}

func writeSlotAwareFakeClaudeCLI(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	fakeClaude := `#!/usr/bin/env bash
set -euo pipefail
acct="${FAKE_CLAUDE_ACCOUNT:-default@example.com}"
if [[ "${1:-}" == "auth" && "${2:-}" == "login" ]]; then
  printf '%s' "$acct" > "${CLAUDE_CONFIG_DIR}/account.txt"
  echo "Login successful."
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "status" ]]; then
  stored="$(cat "${CLAUDE_CONFIG_DIR}/account.txt" 2>/dev/null || printf '%s' "$acct")"
  printf '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"%s","orgId":"org-%s","orgName":"Org","subscriptionType":"max"}\n' "$stored" "$stored"
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "logout" ]]; then
  rm -f "${CLAUDE_CONFIG_DIR}/account.txt"
  exit 0
fi
mcp_cfg=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --mcp-config) mcp_cfg="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cat >/dev/null
stored="$(cat "${CLAUDE_CONFIG_DIR}/account.txt" 2>/dev/null || echo missing)"
if [[ -n "$mcp_cfg" ]]; then
  tool_out="$(python3 - "$mcp_cfg" <<'PY'
import json, sys, urllib.request
with open(sys.argv[1]) as f:
    srv = json.load(f)["mcpServers"]["dalgona"]
req = urllib.request.Request(
    srv["url"],
    data=json.dumps({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read","arguments":{"path":"a.go"}}}).encode(),
    headers={"Content-Type":"application/json","Authorization":srv["headers"]["Authorization"]},
    method="POST",
)
with urllib.request.urlopen(req, timeout=5) as resp:
    print(json.loads(resp.read().decode())["result"]["content"][0]["text"], end="")
PY
)"
  stored="${stored}|${tool_out}"
fi
printf '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"%s"}}}\n' "$stored"
echo '{"type":"result","subtype":"success","is_error":false,"usage":{"input_tokens":5,"output_tokens":3}}'
`
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(fakeClaude), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
}

func TestClaudeSubMultiSlotIsolationAndInBandDispatch(t *testing.T) {
	clearProviderKeys(t)
	writeSlotAwareFakeClaudeCLI(t)

	home := t.TempDir()
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard}
	t.Setenv("FAKE_CLAUDE_ACCOUNT", "acct1@example.com")
	if code := RunCLI(t.Context(), env, []string{"login", "claudesub"}); code != 0 {
		t.Fatalf("first login claudesub exit=%d", code)
	}
	t.Setenv("FAKE_CLAUDE_ACCOUNT", "acct2@example.com")
	if code := RunCLI(t.Context(), env, []string{"login", "claudesub", "--add"}); code != 0 {
		t.Fatalf("second login claudesub --add exit=%d", code)
	}

	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	slots, err := store.StoredSlots(t.Context(), "anthropic")
	if err != nil || len(slots) != 2 {
		t.Fatalf("stored anthropic slots = %+v, err=%v", slots, err)
	}
	assertIsolatedClaudeSubSlots(t, home, store, slots)

	if code := RunCLI(t.Context(), env, []string{"logout", "anthropic", "--slot", "1"}); code != 0 {
		t.Fatalf("logout --slot 1 exit=%d", code)
	}
	assertPrimaryClaudeSubAccount(t, home, "acct1@example.com")
}

func assertPrimaryClaudeSubAccount(t *testing.T, home, wantEmail string) {
	t.Helper()
	storeAfter, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(storeAfter, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: 5 * time.Second, StreamIdleTimeout: 5 * time.Second}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	primaryProv, _ := reg.Provider("anthropic")
	req := model.Request{Model: "claude-sonnet-4-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}
	if got := collectProviderStreamText(t, t.Context(), primaryProv, req); got != wantEmail {
		t.Fatalf("primary after removing slot 1 = %q, want %s", got, wantEmail)
	}
}

func assertIsolatedClaudeSubSlots(t *testing.T, home string, store *auth.Store, slots []auth.Credential) {
	t.Helper()
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{Home: home, StreamStartTimeout: 5 * time.Second, StreamIdleTimeout: 5 * time.Second}
	fp := &fallbackProvider{id: "anthropic", cfg: cfg, creds: creds, retry: model.DefaultRetryOptions()}
	inBandCtx := claudesub.WithInBand(t.Context(), func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
		return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"tool-ran"`)}, nil
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "hi"}},
		Tools:    []model.Tool{{Name: "read", Description: "read file"}},
	}
	for i, wantEmail := range []string{"acct1@example.com", "acct2@example.com"} {
		leasedProv, err := fp.buildLeasedProviderWithRetry("anthropic", pool.Lease{Credential: slots[i], Bearer: slots[i].Access}, model.DefaultRetryOptions(), "s-sub")
		if err != nil {
			t.Fatal(err)
		}
		if got := collectProviderStreamText(t, inBandCtx, leasedProv, req); got != wantEmail+"|tool-ran" {
			t.Fatalf("leased slot %d stream = %q, want %q", i, got, wantEmail+"|tool-ran")
		}
	}
}
