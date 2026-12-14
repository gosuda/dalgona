package app

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

type countingSideEffectTool struct {
	runs *atomic.Int32
}

func (c countingSideEffectTool) Spec() tool.Spec {
	return tool.Spec{
		Name:        "side_effect_probe",
		Description: "Records one external side effect",
		Schema:      jsontext.Value(`{"type":"object","properties":{"label":{"type":"string"}}}`),
	}
}

func (countingSideEffectTool) Class() tool.Class { return tool.ClassEdit }

func (c countingSideEffectTool) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	c.runs.Add(1)
	return tool.Result{Output: []byte(`"effect-recorded"`), OK: true}, nil
}

func TestNegativeControl1_MidStreamFailureNeverSwitchesModelsOrReplaysSideEffects(t *testing.T) {
	clearProviderKeys(t)
	var primaryHits, fallbackHits, sideEffects atomic.Int32
	primarySrv := newPostDeltaDropServer(t, &primaryHits)
	fallbackSrv := newSimpleResponseServer(t, "m2", "illegal-fallback", &fallbackHits)

	host, cwd := newFallbackTestHost(t, primarySrv.URL, fallbackSrv.URL, &sideEffects)
	seedSlots(host.Auth(), "primary", "sk-prim-slot-1", "sk-prim-slot-2")
	seedSlots(host.Auth(), "fallback", "sk-fb-slot-1")

	records := runSingleTurn(t, host, cwd, "primary/m1", "trigger tool then drop")
	assertNegativeControl1Outcome(t, records, primaryHits.Load(), fallbackHits.Load(), sideEffects.Load())
}

func newPostDeltaDropServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/responses":
			hit := hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if hit == 1 {
				_, _ = io.WriteString(w, ""+
					"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call-se-1\",\"name\":\"side_effect_probe\"}}\n\n"+
					"data: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":0,\"delta\":\"{\\\"label\\\":\\\"once\\\"}\"}\n\n"+
					"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call-se-1\",\"name\":\"side_effect_probe\",\"arguments\":\"{\\\"label\\\":\\\"once\\\"}\"}}\n\n"+
					"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
				return
			}
			_, _ = io.WriteString(w, ""+
				"data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial-before-drop\"}\n\n"+
				"data: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"code\":429,\"message\":\"mid-stream drop\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newSimpleResponseServer(t *testing.T, modelID, delta string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"`+modelID+`"}]}`)
		case "/responses":
			hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\""+delta+"\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func assertNegativeControl1Outcome(t *testing.T, records []event.Seqd, primaryHits, fallbackHits, sideEffects int32) {
	t.Helper()
	completed := lastTurnCompleted(t, records)
	if completed.Status != "failed" {
		t.Fatalf("post-delta turn status = %q, want failed", completed.Status)
	}
	if primaryHits != 2 {
		t.Fatalf("primary /responses hits = %d, want 2 (1 tool step + 1 failed post-delta step, 0 slot rotations)", primaryHits)
	}
	if fallbackHits != 0 {
		t.Fatalf("fallback /responses hits = %d, want 0 after post-delta failure", fallbackHits)
	}
	if sideEffects != 1 {
		t.Fatalf("side_effect_probe runs = %d, want 1 (0 replays)", sideEffects)
	}
}

func TestPreDeltaFallbackRotates401429529402ExpiredCleanly(t *testing.T) {
	clearProviderKeys(t)
	var mu sync.Mutex
	var seenAuth []string
	var fallbackHits atomic.Int32

	primarySrv := newPreDeltaFailureServer(t, &mu, &seenAuth)
	fallbackSrv := newSimpleResponseServer(t, "m2", "recovered cleanly", &fallbackHits)

	host, cwd := newFallbackTestHost(t, primarySrv.URL, fallbackSrv.URL, nil)
	seedSlots(host.Auth(), "primary", "sk-slot-401", "sk-slot-429", "sk-slot-529", "sk-slot-402", "sk-slot-expired")
	seedSlots(host.Auth(), "fallback", "sk-fb-good")

	records := runSingleTurn(t, host, cwd, "primary/m1", "pre-delta failover")
	assertPreDeltaFailoverOutcome(t, records, fallbackHits.Load(), &mu, &seenAuth)
}

var preDeltaStatusByAuth = map[string]struct {
	code int
	body string
}{
	"Bearer sk-slot-401":     {http.StatusUnauthorized, `{"error":{"type":"authentication_error","message":"unauthorized"}}`},
	"Bearer sk-slot-429":     {http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error","message":"rate limited"}}`},
	"Bearer sk-slot-529":     {529, `{"error":{"type":"overloaded_error","message":"overloaded"}}`},
	"Bearer sk-slot-402":     {http.StatusPaymentRequired, `{"error":{"code":"insufficient_quota","message":"quota exhausted"}}`},
	"Bearer sk-slot-expired": {http.StatusForbidden, `{"error":{"code":"subscription_expired","message":"plan expired"}}`},
}

func newPreDeltaFailureServer(t *testing.T, mu *sync.Mutex, seenAuth *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/responses":
			header := r.Header.Get("Authorization")
			mu.Lock()
			*seenAuth = append(*seenAuth, header)
			mu.Unlock()
			if reply, ok := preDeltaStatusByAuth[header]; ok {
				http.Error(w, reply.body, reply.code)
				return
			}
			http.Error(w, "unexpected auth "+header, http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func assertPreDeltaFailoverOutcome(t *testing.T, records []event.Seqd, fallbackHits int32, mu *sync.Mutex, seenAuth *[]string) {
	t.Helper()
	completed := lastTurnCompleted(t, records)
	if completed.Status != "completed" {
		t.Fatalf("pre-delta turn status = %q (%s), want completed", completed.Status, completed.Error)
	}
	if fallbackHits != 1 {
		t.Fatalf("fallback hits = %d, want 1", fallbackHits)
	}
	mu.Lock()
	gotAuth := append([]string(nil), (*seenAuth)...)
	mu.Unlock()
	if len(gotAuth) != 5 {
		t.Fatalf("primary tried %d slots (%v), want 5 slots once each", len(gotAuth), gotAuth)
	}
	if text := lastAssistantText(records); text != "recovered cleanly" {
		t.Fatalf("assistant text = %q, want %q", text, "recovered cleanly")
	}
}

func seedSlots(store *auth.Store, provider string, keys ...string) {
	for _, key := range keys {
		_ = store.AddSlot(provider, auth.Credential{Type: "api_key", Key: key})
	}
}

func runSingleTurn(t *testing.T, host *agent.Host, cwd, modelID, prompt string) []event.Seqd {
	t.Helper()
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd, Model: modelID, Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	if submitErr := thread.Submit(t.Context(), agent.Input{Text: prompt}); submitErr != nil {
		t.Fatal(submitErr)
	}
	awaitTurnCompleted(t, updates)
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func TestAppFallback401OAuthRefreshesOnceAndEnforcesReserve(t *testing.T) {
	clearProviderKeys(t)
	var refreshCount, primaryHits, fallbackHits atomic.Int32
	oauthSrv := newMockOAuthRefreshServer(t, &refreshCount)
	apiSrv := newReserveTestAPIServer(t, &primaryHits, &fallbackHits)
	quotaSrv := newReserveTestQuotaServer(t)

	reg := buildReserveTestRegistry(t, oauthSrv.URL, apiSrv.URL, quotaSrv.URL)
	subText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-res", "subagent"), "google", "m1")
	if subText != "from-fallback" || primaryHits.Load() != 0 || fallbackHits.Load() != 1 {
		t.Fatalf("subagent reserve: text=%q primary=%d fallback=%d, want from-fallback with 0 primary hits", subText, primaryHits.Load(), fallbackHits.Load())
	}
	userText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-res", "default"), "google", "m1")
	if userText != "from-primary" || refreshCount.Load() != 1 {
		t.Fatalf("user turn 401 refresh: text=%q refreshes=%d, want from-primary and 1 refresh", userText, refreshCount.Load())
	}
}

func newMockOAuthRefreshServer(t *testing.T, refreshCount *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		refreshCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"refreshed-tok","refresh_token":"ref-2","expires_in":3600}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newReserveTestAPIServer(t *testing.T, primaryHits, fallbackHits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary/responses":
			primaryHits.Add(1)
			if r.Header.Get("Authorization") == "Bearer stale-tok" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"from-primary\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		case "/fallback/responses":
			fallbackHits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"from-fallback\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newReserveTestQuotaServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary" {
			_, _ = io.WriteString(w, `{"used":92,"limit":100}`)
			return
		}
		_, _ = io.WriteString(w, `{"used":20,"limit":100}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func buildReserveTestRegistry(t *testing.T, oauthURL, apiURL, quotaURL string) *model.Registry {
	t.Helper()
	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.AddSlot("google", auth.Credential{Type: "oauth", Access: "stale-tok", Refresh: "ref-1", AccountID: "acct-1"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-openai-ok"})
	lookup := func(id string) (oauth.Provider, bool) {
		if id == "google" {
			return oauth.Provider{ID: "google", TokenURL: oauthURL}, true
		}
		return oauth.ProviderByID(id)
	}
	creds := newCredentials(store, config.ProductDal, nil, lookup)
	creds.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{
		Store: store,
		Endpoints: map[string]string{
			"google": quotaURL + "/primary",
		},
	})
	_ = creds.quotas.FetchAll(t.Context(), []string{"google", "openai"}, true)
	cfg := config.Config{
		Home:               home,
		Preset:             "res",
		UsageReservePct:    10,
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"google": {Wire: config.WireOpenAIResponses, BaseURL: apiURL + "/primary"},
			"openai": {Wire: config.WireOpenAIResponses, BaseURL: apiURL + "/fallback"},
		},
		Presets: map[string]config.PresetSpec{
			"res": {Name: "res", Default: "google/m1", Fallbacks: []string{"openai/m2"}},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func collectStreamText(t *testing.T, reg *model.Registry, ctx context.Context, provider, modelName string) string {
	t.Helper()
	stream, err := reg.Stream(ctx, provider, model.Request{Model: modelName, Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for ev := range stream.Events() {
		switch e := ev.(type) {
		case model.TextDelta:
			out.WriteString(e.Text)
		case model.Error:
			t.Fatalf("unexpected stream error: %v", e.Err)
		}
	}
	return out.String()
}

func newFallbackTestHost(t *testing.T, primaryURL, fallbackURL string, sideEffects *atomic.Int32) (*agent.Host, string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	body := `
preset = "resilience"
tool_mode = "normal"

[presets.resilience]
default = "primary/m1"
fallbacks = ["fallback/m2"]

[providers.primary]
wire = "openai-responses"
base_url = "` + primaryURL + `"

[providers.fallback]
wire = "openai-responses"
base_url = "` + fallbackURL + `"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := Options{Product: config.ProductDal, Cwd: cwd}
	if sideEffects != nil {
		opts.Batteries = func(context.Context, Base) (Batteries, error) {
			return Batteries{
				Tools: func(context.Context, string) []tool.Tool {
					return []tool.Tool{countingSideEffectTool{runs: sideEffects}}
				},
			}, nil
		}
	}
	host, closeHost, err := NewHost(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := closeHost(); closeErr != nil {
			t.Errorf("close host: %v", closeErr)
		}
	})
	return host, cwd
}

func lastTurnCompleted(t *testing.T, records []event.Seqd) event.TurnCompleted {
	t.Helper()
	for i := len(records) - 1; i >= 0; i-- {
		if done, ok := records[i].Event.(event.TurnCompleted); ok {
			return done
		}
	}
	t.Fatal("no TurnCompleted event recorded")
	return event.TurnCompleted{}
}

func lastAssistantText(records []event.Seqd) string {
	for i := len(records) - 1; i >= 0; i-- {
		if msg, ok := records[i].Event.(event.AssistantMessage); ok {
			return msg.Text
		}
	}
	return ""
}

func TestAppFallbackUsesRoleSpecificPresetFallbacks(t *testing.T) {
	clearProviderKeys(t)
	srv := newRoleFallbackAPIServer(t)
	reg := buildRoleFallbackRegistry(t, srv.URL)

	slowText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-role", "slow"), "primary", "m1")
	if slowText != "slow-fb" {
		t.Fatalf("slow role fallback text = %q, want slow-fb", slowText)
	}
	smolText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-role", "smol"), "primary", "m1")
	if smolText != "smol-fb" {
		t.Fatalf("smol role fallback text = %q, want smol-fb", smolText)
	}
	defText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-role", "default"), "primary", "m1")
	if defText != "default-fb" {
		t.Fatalf("default role fallback text = %q, want default-fb", defText)
	}
}

func newRoleFallbackAPIServer(t *testing.T) *httptest.Server {
	t.Helper()
	replies := map[string]string{
		"/defaultfb/responses": "default-fb",
		"/slowfb/responses":    "slow-fb",
		"/smolfb/responses":    "smol-fb",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary/responses" {
			http.Error(w, `{"error":{"type":"rate_limit_error","message":"limit"}}`, http.StatusTooManyRequests)
			return
		}
		delta, ok := replies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\""+delta+"\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func buildRoleFallbackRegistry(t *testing.T, baseURL string) *model.Registry {
	t.Helper()
	home := t.TempDir()
	store := loadStore(t, home)
	for _, prov := range []string{"primary", "defaultfb", "slowfb", "smolfb"} {
		_ = store.AddSlot(prov, auth.Credential{Type: "api_key", Key: "sk-" + prov})
	}
	creds := newCredentials(store, config.ProductDal, nil)
	cfg := config.Config{
		Home:               home,
		Preset:             "roles",
		UsageReservePct:    10,
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"primary":   {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/primary"},
			"defaultfb": {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/defaultfb"},
			"slowfb":    {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/slowfb"},
			"smolfb":    {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/smolfb"},
		},
		Presets: map[string]config.PresetSpec{
			"roles": {
				Name:    "roles",
				Default: "primary/m1",
				Roles: map[string]config.PresetRoleSpec{
					"default": {Model: "primary/m1", Fallbacks: []string{"defaultfb/m-def"}},
					"slow":    {Model: "primary/m1", Fallbacks: []string{"slowfb/m-slow"}},
					"smol":    {Model: "primary/m1", Fallbacks: []string{"smolfb/m-smol"}},
				},
			},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestAppFallbackReadsAgentContextRoleSessionAndNotice(t *testing.T) {
	clearProviderKeys(t)
	srv := newRoleFallbackAPIServer(t)
	reg := buildRoleFallbackRegistry(t, srv.URL)

	var notices []string
	var mu sync.Mutex
	ctx := agent.WithFallbackContext(t.Context(), agent.FallbackContext{
		SessionID: "thread-agent-1",
		Role:      "slow",
		OnNotice: func(msg string) {
			mu.Lock()
			notices = append(notices, msg)
			mu.Unlock()
		},
	})
	got := collectStreamText(t, reg, ctx, "primary", "m1")
	if got != "slow-fb" {
		t.Fatalf("agent FallbackContext text = %q, want slow-fb", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notices) == 0 {
		t.Fatal("expected fallback hop notice via agent.FallbackContext.OnNotice")
	}
}

type noticeCaptureHandler struct {
	mu   *sync.Mutex
	msgs *[]string
}

func (h noticeCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h noticeCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	*h.msgs = append(*h.msgs, r.Message)
	return nil
}
func (h noticeCaptureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h noticeCaptureHandler) WithGroup(string) slog.Handler      { return h }

func TestHostLivePresetUpdatesNextTurnAndLogsNotice(t *testing.T) {
	clearProviderKeys(t)
	srv := newLiveSwitchServer(t)
	var mu sync.Mutex
	var logs []string
	host, cwd := newLivePresetTestHost(t, srv.URL, slog.New(noticeCaptureHandler{mu: &mu, msgs: &logs}))
	seedSlots(host.Auth(), "primary", "sk-p")
	seedSlots(host.Auth(), "fallback", "sk-f1")
	seedSlots(host.Auth(), "defaultfb", "sk-f2")

	rec1 := runSingleTurn(t, host, cwd, "primary/m1", "first")
	if got := lastAssistantText(rec1); got != "fb-one" {
		t.Fatalf("initial preset text = %q, want fb-one", got)
	}
	if _, err := host.WriteCheckedSettings("", nil, config.SettingEdit{Key: "preset", Value: "two"}, config.SettingEdit{Key: "usage_reserve_pct", Value: 15}); err != nil {
		t.Fatal(err)
	}
	rec2 := runSingleTurn(t, host, cwd, "primary/m1", "second")
	if got := lastAssistantText(rec2); got != "fb-two" {
		t.Fatalf("live-updated preset text = %q, want fb-two", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if !containsMessage(logs, "agent: model fallback") {
		t.Fatalf("expected agent fallback notice log, got %v", logs)
	}
}

func containsMessage(items []string, want string) bool {
	for _, s := range items {
		if s == want {
			return true
		}
	}
	return false
}

func newLiveSwitchServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary/models", "/one/models", "/two/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/primary/responses":
			http.Error(w, `{"error":{"type":"rate_limit_error","message":"busy"}}`, http.StatusTooManyRequests)
		case "/one/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"fb-one\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		case "/two/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"fb-two\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newLivePresetTestHost(t *testing.T, baseURL string, logger *slog.Logger) (*agent.Host, string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	body := `
preset = "one"
tool_mode = "normal"

[presets.one]
default = "primary/m1"
fallbacks = ["fallback/m1"]

[presets.two]
default = "primary/m1"
fallbacks = ["defaultfb/m1"]

[providers.primary]
wire = "openai-responses"
base_url = "` + baseURL + `/primary"

[providers.fallback]
wire = "openai-responses"
base_url = "` + baseURL + `/one"

[providers.defaultfb]
wire = "openai-responses"
base_url = "` + baseURL + `/two"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := closeHost(); closeErr != nil {
			t.Errorf("close host: %v", closeErr)
		}
	})
	return host, cwd
}

func startTransientFallbackServer(t *testing.T, slot1Hits, slot2Hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-slot-1" {
			slot2Hits.Add(1)
			http.Error(w, "unexpected slot 2 hit", http.StatusBadRequest)
			return
		}
		writeTransientSlot1Response(w, slot1Hits.Add(1))
	}))
}

func writeTransientSlot1Response(w http.ResponseWriter, hit int32) {
	switch hit {
	case 1:
		w.Header().Set("Retry-After", "65")
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	case 2:
		http.Error(w, "gateway timeout", http.StatusRequestTimeout)
	case 3:
		http.Error(w, "internal error", http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered-transient\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}
}

func TestFallbackProviderPreservesRetryWatchAndRetriesTransientPreDelta(t *testing.T) {
	clearProviderKeys(t)
	var slot1Hits, slot2Hits, retryEvents atomic.Int32
	srv := startTransientFallbackServer(t, &slot1Hits, &slot2Hits)
	defer srv.Close()

	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-slot-1"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-slot-2"})
	creds := newCredentials(store, config.ProductDal, nil)
	cfg := config.Config{
		Home:               home,
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"openai": {Wire: config.WireOpenAIResponses, BaseURL: srv.URL},
		},
	}
	reg, err := creds.registry(cfg, func(int, model.Verdict, int, time.Duration) {
		retryEvents.Add(1)
	})
	if err != nil {
		t.Fatal(err)
	}
	disableProviderRetrySleep(reg, "openai")

	var attendedCalls, tickCalls atomic.Int32
	ctx := model.WithRetryWatch(t.Context(), model.RetryWatch{
		Attended:   func() bool { attendedCalls.Add(1); return true },
		Tick:       func(time.Duration) { tickCalls.Add(1) },
		ReplaySafe: func() bool { return true },
	})
	got := collectStreamText(t, reg, ctx, "openai", "m1")
	if got != "recovered-transient" {
		t.Fatalf("stream text = %q, want recovered-transient", got)
	}
	if slot1Hits.Load() != 4 || slot2Hits.Load() != 0 {
		t.Fatalf("hits slot1=%d slot2=%d, want 4 and 0", slot1Hits.Load(), slot2Hits.Load())
	}
	if attendedCalls.Load() == 0 || tickCalls.Load() == 0 || retryEvents.Load() != 3 {
		t.Fatalf("RetryWatch/OnRetry callbacks attended=%d ticks=%d retries=%d, want >0, >0, 3", attendedCalls.Load(), tickCalls.Load(), retryEvents.Load())
	}
}

func disableProviderRetrySleep(reg *model.Registry, providerID string) {
	orig, ok := reg.Provider(providerID)
	if !ok {
		return
	}
	switch fp := orig.(type) {
	case *fallbackProvider:
		fp.retry.Sleep = func(context.Context, time.Duration) error { return nil }
	case fallbackImageProvider:
		fp.retry.Sleep = func(context.Context, time.Duration) error { return nil }
	}
}

func startReserveQuotaServer(t *testing.T, quotaHits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		quotaHits.Add(1)
		if r.URL.Path == "/primary" {
			_, _ = io.WriteString(w, `{"used":95,"limit":100}`)
			return
		}
		_, _ = io.WriteString(w, `{"used":10,"limit":100}`)
	}))
}

func waitCachedQuota(t *testing.T, quotas *auth.QuotaFetcher, provider string, quotaHits *atomic.Int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := quotas.CachedRemainingPct(provider, ""); ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("background quota refresh did not populate cache (hits=%d)", quotaHits.Load())
}

func TestHostSharesQuotaFetcherAndTriggerRefreshEnforcesReserve(t *testing.T) {
	clearProviderKeys(t)
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeHost() }()
	if host.Quotas() == nil {
		t.Fatal("host.Quotas() = nil, want shared QuotaFetcher from app.NewHost")
	}

	var quotaHits, primaryHits, fallbackHits atomic.Int32
	quotaSrv := startReserveQuotaServer(t, &quotaHits)
	defer quotaSrv.Close()
	apiSrv := newReserveTestAPIServer(t, &primaryHits, &fallbackHits)

	store := loadStore(t, t.TempDir())
	_ = store.AddSlot("google", auth.Credential{Type: "api_key", Key: "sk-prim"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-fallback"})
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	creds.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{
		Store: store,
		Endpoints: map[string]string{
			"google": quotaSrv.URL + "/primary",
		},
	})
	cfg := config.Config{
		Home:               storeHome(store),
		Preset:             "res",
		UsageReservePct:    10,
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"google": {Wire: config.WireOpenAIResponses, BaseURL: apiSrv.URL + "/primary"},
			"openai": {Wire: config.WireOpenAIResponses, BaseURL: apiSrv.URL + "/fallback"},
		},
		Presets: map[string]config.PresetSpec{
			"res": {Name: "res", Default: "google/m1", Fallbacks: []string{"openai/m2"}},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	creds.triggerQuotaRefresh(cfg)
	waitCachedQuota(t, creds.quotas, "google", &quotaHits)
	subText := collectStreamText(t, reg, WithFallbackContext(t.Context(), "s-auto-refresh", "subagent"), "google", "m1")
	if subText != "from-fallback" || primaryHits.Load() != 0 || fallbackHits.Load() != 1 {
		t.Fatalf("auto-refreshed reserve: text=%q primary=%d fallback=%d, want from-fallback with 0 primary hits", subText, primaryHits.Load(), fallbackHits.Load())
	}
}

func storeHome(store *auth.Store) string {
	return store.Dir()
}

func TestAppFallbackExhaustionPreservesOverflowStatusAndBodyForRecovery(t *testing.T) {
	clearProviderKeys(t)
	overflowBody := `{"error":{"code":"context_length_exceeded","message":"prompt exceeds maximum context length"}}`
	var primaryHits, fallbackHits atomic.Int32
	srv := newOverflowFallbackServer(t, overflowBody, &primaryHits, &fallbackHits)

	assertDirectFallbackOverflowError(t, srv.URL, overflowBody)
	primaryHits.Store(0)
	fallbackHits.Store(0)

	host, cwd := newOverflowRecoveryHost(t, srv.URL)
	seedSlots(host.Auth(), "primary", "sk-prim")
	seedSlots(host.Auth(), "fallback", "sk-fb")
	records := runOverflowRecoveryTurns(t, host, cwd)
	assertOverflowRecoverySucceeded(t, records, primaryHits.Load(), fallbackHits.Load())
}

func runOverflowRecoveryTurns(t *testing.T, host *agent.Host, cwd string) []event.Seqd {
	t.Helper()
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd, Model: "primary/m1", Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	if submitErr := thread.Submit(t.Context(), agent.Input{Text: strings.Repeat("history ", 40)}); submitErr != nil {
		t.Fatal(submitErr)
	}
	awaitTurnCompleted(t, updates)
	if submitErr := thread.Submit(t.Context(), agent.Input{Text: "trigger overflow recovery"}); submitErr != nil {
		t.Fatal(submitErr)
	}
	awaitTurnCompleted(t, updates)
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func newOverflowFallbackServer(t *testing.T, overflowBody string, primaryHits, fallbackHits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary/models", "/fallback/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/primary/responses":
			serveOverflowPrimary(w, r, overflowBody, primaryHits)
		case "/fallback/responses":
			fallbackHits.Add(1)
			http.Error(w, overflowBody, http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serveOverflowPrimary(w http.ResponseWriter, r *http.Request, overflowBody string, primaryHits *atomic.Int32) {
	body, _ := io.ReadAll(r.Body)
	text := string(body)
	if strings.Contains(text, `"big"`) || (strings.Contains(text, "trigger overflow recovery") && primaryHits.Add(1) == 1) {
		http.Error(w, overflowBody, http.StatusBadRequest)
		return
	}
	if strings.Contains(text, "history ") && !strings.Contains(text, "trigger overflow recovery") {
		writeOverflowTextSSE(w, strings.Repeat("reply ", 40))
		return
	}
	writeOverflowTextSSE(w, "brief summary")
}

func writeOverflowTextSSE(w http.ResponseWriter, delta string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\""+delta+"\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
}

func assertDirectFallbackOverflowError(t *testing.T, baseURL, overflowBody string) {
	t.Helper()
	home := t.TempDir()
	store := loadStore(t, home)
	_ = store.AddSlot("primary", auth.Credential{Type: "api_key", Key: "sk-prim"})
	_ = store.AddSlot("fallback", auth.Credential{Type: "api_key", Key: "sk-fb"})
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{
		Home:               home,
		Preset:             "ov",
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"primary":  {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/primary"},
			"fallback": {Wire: config.WireOpenAIResponses, BaseURL: baseURL + "/fallback"},
		},
		Presets: map[string]config.PresetSpec{
			"ov": {Name: "ov", Default: "primary/m1", Fallbacks: []string{"fallback/m1"}},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := reg.Stream(t.Context(), "primary", model.Request{Model: "m1", Messages: []model.Message{{Role: "user", Text: "big"}}})
	if err != nil {
		t.Fatal(err)
	}
	var gotErr *model.Error
	for ev := range stream.Events() {
		if e, ok := ev.(model.Error); ok {
			copyErr := e
			gotErr = &copyErr
		}
	}
	if gotErr == nil {
		t.Fatal("expected model.Error event from exhausted fallback stream")
	}
	if gotErr.Status != http.StatusBadRequest || !strings.Contains(string(gotErr.Body), "context_length_exceeded") {
		t.Fatalf("emitted model.Error = status:%d body:%q, want 400 with %q", gotErr.Status, gotErr.Body, overflowBody)
	}
	if verdict := model.Classify(gotErr.Status, gotErr.Body); verdict != model.Overflow {
		t.Fatalf("model.Classify(%d, %q) = %v, want Overflow", gotErr.Status, gotErr.Body, verdict)
	}
}

func newOverflowRecoveryHost(t *testing.T, baseURL string) (*agent.Host, string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	body := `
preset = "ov"
tool_mode = "normal"
compaction_keep_tokens = 1

[presets.ov]
default = "primary/m1"
fallbacks = ["fallback/m1"]

[providers.primary]
wire = "openai-responses"
base_url = "` + baseURL + `/primary"

[providers.fallback]
wire = "openai-responses"
base_url = "` + baseURL + `/fallback"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	return host, cwd
}

func assertOverflowRecoverySucceeded(t *testing.T, records []event.Seqd, primaryHits, fallbackHits int32) {
	t.Helper()
	completed := lastTurnCompleted(t, records)
	if completed.Status != "completed" {
		t.Fatalf("overflow turn status = %q (%s), want completed after overflow recovery (primary=%d fallback=%d)", completed.Status, completed.Error, primaryHits, fallbackHits)
	}
	compacted := false
	for _, rec := range records {
		if _, ok := rec.Event.(event.Compaction); ok {
			compacted = true
		}
	}
	if !compacted {
		t.Fatalf("expected event.Compaction during overflow recovery, got records=%d", len(records))
	}
}

func TestAppFallbackPersistsServingModelForUsageAndSpend(t *testing.T) {
	clearProviderKeys(t)
	srv := newFallbackSpendServer(t)
	defer srv.Close()

	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	cfgBody := `
preset = "fb-usage"
tool_mode = "normal"

[presets.fb-usage]
default = "primary/m1"
fallbacks = ["fallback/m2"]

[providers.primary]
wire = "openai-responses"
base_url = "` + srv.URL + `/primary"

[providers.fallback]
wire = "openai-responses"
base_url = "` + srv.URL + `/fallback"

[models."primary/m1"]
input_usd_per_mtok = 100.0
output_usd_per_mtok = 100.0

[models."fallback/m2"]
input_usd_per_mtok = 2.0
output_usd_per_mtok = 10.0
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeHost() }()
	seedSlots(host.Auth(), "primary", "sk-prim")
	seedSlots(host.Auth(), "fallback", "sk-fb")

	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd, Model: "primary/m1", Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	if err = thread.Submit(t.Context(), agent.Input{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	awaitTurnCompleted(t, updates)
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	sess := agent.SummarizeSessionEvents(records, records[len(records)-1].Seq)
	ledger := agent.ReduceSpend(map[string]*agent.CachedSessionSpend{thread.ID(): sess}, host.Config(), thread.ID())
	assertFallbackSpendAttributed(t, ledger)
}

func newFallbackSpendServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/primary/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/fallback/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m2"}]}`)
		case "/primary/responses":
			http.Error(w, `{"error":{"type":"rate_limit_error","message":"busy"}}`, http.StatusTooManyRequests)
		case "/fallback/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"served by fallback\"}\n\n"+
				"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":1000,\"output_tokens\":10}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
}

func assertFallbackSpendAttributed(t *testing.T, ledger agent.SpendLedger) {
	t.Helper()
	if len(ledger.Models) != 1 || ledger.Models[0].Provider != "fallback" || ledger.Models[0].Model != "m2" {
		t.Fatalf("ledger.Models = %+v, want single fallback/m2 row", ledger.Models)
	}
	if ledger.Models[0].InputTokens != 1000 || ledger.Models[0].OutputTokens != 10 || ledger.TotalMicros != 2100 {
		t.Fatalf("fallback spend = %+v total=%d, want 1000/10 tokens and 2100 micros", ledger.Models[0], ledger.TotalMicros)
	}
}

func newThreadPresetFallbackServer(globalHits, threadHits *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/primary/"):
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"quota exhausted"}}`)
		case strings.HasPrefix(r.URL.Path, "/globalfb/"):
			globalHits.Add(1)
			writeOverflowTextSSE(w, "global-fallback")
		case strings.HasPrefix(r.URL.Path, "/threadfb/"):
			threadHits.Add(1)
			writeOverflowTextSSE(w, "thread-fallback")
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestThreadPresetOverrideDrivesFallbackSelection(t *testing.T) {
	clearProviderKeys(t)
	var globalHits, threadHits atomic.Int32
	srv := newThreadPresetFallbackServer(&globalHits, &threadHits)
	defer srv.Close()

	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedSlots(store, "primary", "sk-p")
	seedSlots(store, "globalfb", "sk-g")
	seedSlots(store, "threadfb", "sk-t")

	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{
		Home:               storeHome(store),
		Preset:             "global-preset",
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"primary":  {Wire: config.WireOpenAIResponses, BaseURL: srv.URL + "/primary"},
			"globalfb": {Wire: config.WireOpenAIResponses, BaseURL: srv.URL + "/globalfb"},
			"threadfb": {Wire: config.WireOpenAIResponses, BaseURL: srv.URL + "/threadfb"},
		},
		Presets: map[string]config.PresetSpec{
			"global-preset": {Name: "global-preset", Default: "primary/m1", Fallbacks: []string{"globalfb/m1"}},
			"thread-preset": {Name: "thread-preset", Default: "primary/m1", Fallbacks: []string{"threadfb/m1"}},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := agent.WithFallbackContext(t.Context(), agent.FallbackContext{
		SessionID: "t-preset",
		Role:      "default",
		Preset:    "thread-preset",
	})
	got := collectStreamText(t, reg, ctx, "primary", "m1")
	if got != "thread-fallback" || threadHits.Load() != 1 || globalHits.Load() != 0 {
		t.Fatalf("thread preset fallback = %q (thread=%d global=%d), want thread-fallback", got, threadHits.Load(), globalHits.Load())
	}
}

func TestMultiEnvCredentialsRotateWithoutPreset(t *testing.T) {
	clearProviderKeys(t)
	var key1Hits, key2Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer sk-qwen-1":
			key1Hits.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"quota exhausted"}}`)
		case "Bearer sk-qwen-2":
			key2Hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"qwen-key-2-ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.Error(w, "unexpected auth: "+r.Header.Get("Authorization"), http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	t.Setenv("ALIBABA_TOKEN_PLAN_API_KEY", "sk-qwen-1")
	t.Setenv("DASHSCOPE_API_KEY", "sk-qwen-2")
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{
		Home:               storeHome(store),
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"qwen": {BaseURL: srv.URL},
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := collectStreamText(t, reg, t.Context(), "qwen", "qwen3-coder-plus")
	if got != "qwen-key-2-ok" || key1Hits.Load() < 1 || key2Hits.Load() != 1 {
		t.Fatalf("multi-env qwen rotation = %q (k1=%d k2=%d), want qwen-key-2-ok", got, key1Hits.Load(), key2Hits.Load())
	}
}

func TestCustomAPIKeyEnvRotatesWithoutPreset(t *testing.T) {
	clearProviderKeys(t)
	var key1Hits, key2Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer sk-alt-1":
			key1Hits.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"quota exhausted"}}`)
		case "Bearer sk-std-2":
			key2Hits.Add(1)
			writeOverflowTextSSE(w, "custom-env-key-2-ok")
		default:
			http.Error(w, "unexpected auth: "+r.Header.Get("Authorization"), http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	t.Setenv("CUSTOM_OPENAI_ENV", "sk-alt-1")
	t.Setenv("OPENAI_API_KEY", "sk-std-2")
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDal, nil)
	defer creds.close()
	cfg := config.Config{
		Home:               storeHome(store),
		StreamStartTimeout: time.Minute,
		StreamIdleTimeout:  time.Minute,
		Providers: map[string]config.ProviderSpec{
			"openai": {Wire: config.WireOpenAIResponses, BaseURL: srv.URL, APIKeyEnv: "CUSTOM_OPENAI_ENV"}, //nolint:gosec // G101: environment variable name in test config
		},
	}
	reg, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := collectStreamText(t, reg, t.Context(), "openai", "gpt-5")
	if got != "custom-env-key-2-ok" || key1Hits.Load() < 1 || key2Hits.Load() != 1 {
		t.Fatalf("custom api_key_env rotation = %q (k1=%d k2=%d), want custom-env-key-2-ok", got, key1Hits.Load(), key2Hits.Load())
	}
}
