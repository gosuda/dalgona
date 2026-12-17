package fallback_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	model "github.com/gosuda/dalgona/llm"
)

func scriptedStream(ctx context.Context, events ...model.Event) model.Stream {
	stream := model.NewEventStream(ctx, len(events)+1)
	go func() {
		for _, event := range events {
			stream.Emit(event)
		}
		stream.Finish(nil)
	}()
	return stream
}

func TestRouterFollowsTwoTierOrderAndProjectsCrossWire(t *testing.T) {
	store := seedFallbackStore(t)
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	var attempts []string
	var capturedReq model.Request
	opener := twoTierOpener(&attempts, &capturedReq)

	plan := fallback.Plan{
		SessionID: "sess-1",
		Role:      "lead",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium", "high", "max"}},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "openrouter", Model: "claude-opus-5-5", Wire: "chat-completions"},
		},
		FallbackChain: []fallback.Candidate{
			{Provider: "openai", Model: "gpt-6.1-sol", Wire: "openai-responses", Efforts: []string{"low", "medium", "high"}},
		},
		RevertPolicy: fallback.RevertCooldownExpiry,
	}
	req := model.Request{
		Model:     "claude-opus-5-5",
		Reasoning: "max",
		Messages: []model.Message{
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "bad/id:1", Name: "read", Args: jsontext.Value(`{}`), Signature: "foreign-sig"}}},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "bad/id:1", Name: "read", Output: jsontext.Value(`"done"`)}}},
		},
	}

	var notices []string
	var text string
	outcome, err := router.Execute(t.Context(), plan, req, fallback.Callbacks{
		Open: opener,
		Emit: func(e model.Event) {
			if delta, ok := e.(model.TextDelta); ok {
				text += delta.Text
			}
		},
		OnNotice: func(notice string) { notices = append(notices, notice) },
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	checkTwoTierResult(t, twoTierObserved{attempts: attempts, outcome: outcome, text: text, captured: capturedReq, notices: notices})
}

type twoTierObserved struct {
	attempts []string
	outcome  fallback.Outcome
	text     string
	captured model.Request
	notices  []string
}

func seedFallbackStore(t *testing.T) *auth.Store {
	t.Helper()
	for _, provider := range auth.Providers() {
		for _, env := range auth.ProviderEnvNames(provider) {
			t.Setenv(env, "")
		}
	}
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-slot-1"})
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-slot-2"})
	_ = store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-slot-1"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai-slot-1"})
	return store
}

func twoTierOpener(attempts *[]string, captured *model.Request) fallback.StreamOpener {
	return func(ctx context.Context, target fallback.Candidate, lease pool.Lease, req model.Request) (model.Stream, error) {
		*attempts = append(*attempts, target.Selector()+":"+twoTierBearerLabel(lease.Bearer))
		switch len(*attempts) {
		case 1:
			return scriptedStream(ctx, model.Error{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"rate_limit_error"}}`), Err: errors.New("rate limit")}), nil
		case 2:
			return scriptedStream(ctx, model.Error{Status: http.StatusPaymentRequired, Body: []byte(`{"error":{"code":"insufficient_quota"}}`), Err: errors.New("quota")}), nil
		case 3:
			return scriptedStream(ctx, model.Error{Status: 529, Err: errors.New("overloaded")}), nil
		default:
			*captured = req
			return scriptedStream(ctx, model.TextDelta{Text: "ok from tier 2"}, model.Done{StopReason: "stop"}), nil
		}
	}
}

func twoTierBearerLabel(bearer string) string {
	switch bearer {
	case "sk-ant-slot-1":
		return "anthropic-first"
	case "sk-ant-slot-2":
		return "anthropic-second"
	case "sk-or-slot-1":
		return "openrouter"
	case "sk-oai-slot-1":
		return "openai"
	default:
		return "unexpected"
	}
}

func checkTwoTierResult(t *testing.T, got twoTierObserved) {
	t.Helper()
	wantOrder := []string{
		"anthropic/claude-opus-5-5:anthropic-first",
		"anthropic/claude-opus-5-5:anthropic-second",
		"openrouter/claude-opus-5-5:openrouter",
		"openai/gpt-6.1-sol:openai",
	}
	if strings.Join(got.attempts, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("attempt order = %v, want %v", got.attempts, wantOrder)
	}
	checkTwoTierOutcomeAndProjection(t, got)
}

func checkTwoTierOutcomeAndProjection(t *testing.T, got twoTierObserved) {
	t.Helper()
	summary := [4]any{got.outcome.IsFallback, got.outcome.ServingProvider, got.outcome.ServingModel, got.text}
	if summary != [4]any{true, "openai", "gpt-6.1-sol", "ok from tier 2"} {
		t.Fatalf("outcome = %+v, text = %q", got.outcome, got.text)
	}
	if got.captured.Reasoning != "high" || len(got.notices) == 0 {
		t.Fatalf("reasoning = %q, notices = %v", got.captured.Reasoning, got.notices)
	}
	if got.captured.Messages[0].ToolCalls[0].Signature != "" || got.captured.Messages[0].ToolCalls[0].ID != got.captured.Messages[1].ToolResults[0].ID {
		t.Fatalf("cross-wire projection failed: %+v", got.captured.Messages)
	}
}

func TestRouterForbidsFallbackAfterDeltaEmitted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-11111111"})
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-22222222"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai-11111111"})

	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	calls := 0
	opener := func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		calls++
		return scriptedStream(ctx,
			model.TextDelta{Text: "partial"},
			model.Error{Status: http.StatusTooManyRequests, Err: errors.New("mid-stream cut")},
		), nil
	}
	plan := fallback.Plan{
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-6.1-sol"}},
	}
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	if err == nil || calls != 1 || outcome.State != fallback.StateTerminalExhausted {
		t.Fatalf("post-delta Execute = (%+v, %v) after %d calls; want 1 call and TerminalExhausted", outcome, err, calls)
	}
}

func TestRouterWireNativeHandoffUpdatesServingModelAndRevertNeverPins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-11111111"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai-11111111"})

	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	handoffOutcome, err := router.Execute(t.Context(), fallback.Plan{
		SessionID: "s-handoff",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
	}, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		return scriptedStream(ctx,
			model.Handoff{From: "claude-opus-5-5", To: "claude-sonnet-5-5"},
			model.TextDelta{Text: "hi"},
			model.Done{StopReason: "stop"},
		), nil
	}})
	if err != nil || handoffOutcome.ServingModel != "claude-sonnet-5-5" {
		t.Fatalf("handoff outcome = %+v, %v", handoffOutcome, err)
	}

	plan := fallback.Plan{
		SessionID:     "s-pin",
		Role:          "lead",
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-6.1-sol"}},
		RevertPolicy:  fallback.RevertNever,
	}
	first := true
	var secondProvider string
	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		if first && target.Provider == "anthropic" {
			first = false
			return scriptedStream(ctx, model.Error{Status: http.StatusPaymentRequired, Err: errors.New("quota")}), nil
		}
		secondProvider = target.Provider
		return scriptedStream(ctx, model.TextDelta{Text: "ok"}, model.Done{StopReason: "stop"}), nil
	}
	if _, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener}); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	secondProvider = ""
	if _, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener}); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	if secondProvider != "openai" {
		t.Fatalf("RevertNever did not stay pinned on openai; got %q", secondProvider)
	}
}

func TestRouterRevertNeverClampsSameWireEffortAndAdvancesOnFailure(t *testing.T) {
	store := seedFallbackStore(t)
	_ = store.AddSlot("anthropic-mirror", auth.Credential{Type: "api_key", Key: "sk-mirror-slot-1"})
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	plan := fallback.Plan{
		SessionID: "s-same-wire",
		Role:      "lead",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium", "high", "max"}},
		FallbackChain: []fallback.Candidate{
			{Provider: "anthropic-mirror", Model: "claude-haiku-4-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium"}},
			{Provider: "openai", Model: "gpt-5.4-mini", Wire: "openai-responses", Efforts: []string{"low"}},
		},
		RevertPolicy: fallback.RevertNever,
	}
	var seenModels, seenEfforts []string
	turn := 0
	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, req model.Request) (model.Stream, error) {
		seenModels = append(seenModels, target.Selector())
		seenEfforts = append(seenEfforts, req.Reasoning)
		if target.Provider == "anthropic" || (turn == 2 && target.Provider == "anthropic-mirror") {
			return scriptedStream(ctx, model.Error{Status: http.StatusPaymentRequired, Err: errors.New("quota")}), nil
		}
		return scriptedStream(ctx, model.TextDelta{Text: target.Model}, model.Done{StopReason: "stop"}), nil
	}
	req := model.Request{Model: "claude-opus-5-5", Reasoning: "max"}
	for turn = range 3 {
		if _, err := router.Execute(t.Context(), plan, req, fallback.Callbacks{Open: opener}); err != nil {
			t.Fatalf("turn %d: %v", turn, err)
		}
	}
	wantModels := "anthropic/claude-opus-5-5,anthropic/claude-opus-5-5,anthropic-mirror/claude-haiku-4-5,anthropic-mirror/claude-haiku-4-5,anthropic-mirror/claude-haiku-4-5,openai/gpt-5.4-mini"
	wantEfforts := "max,max,medium,medium,medium,low"
	if strings.Join(seenModels, ",") != wantModels || strings.Join(seenEfforts, ",") != wantEfforts {
		t.Fatalf("models=%v efforts=%v; want %s / %s", seenModels, seenEfforts, wantModels, wantEfforts)
	}
}

func TestRouterForwardsRetryAfterToPoolCooldown(t *testing.T) {
	store := seedFallbackStore(t)
	clock := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	credPool := pool.New(pool.Options{Store: store, Now: func() time.Time { return clock }})
	router := fallback.NewRouter(credPool)

	opener := func(ctx context.Context, _ fallback.Candidate, lease pool.Lease, _ model.Request) (model.Stream, error) {
		if lease.Bearer == "sk-ant-slot-1" {
			return scriptedStream(ctx, model.Error{
				Status: http.StatusTooManyRequests,
				Err:    &model.HTTPError{Status: http.StatusTooManyRequests, RetryAfter: 5 * time.Minute, Err: errors.New("429")},
			}), nil
		}
		return scriptedStream(ctx, model.TextDelta{Text: "ok"}, model.Done{StopReason: "stop"}), nil
	}
	plan := fallback.Plan{Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"}}
	if _, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	summaries, err := credPool.Summaries(t.Context(), "anthropic", "")
	if err != nil {
		t.Fatalf("Summaries: %v", err)
	}
	for _, s := range summaries {
		if s.Label == "api-key-1" {
			if s.Status != pool.SlotRateLimited || !s.Until.Equal(clock.Add(5*time.Minute)) {
				t.Fatalf("api-key-1 cooldown = %+v, want Until=%v", s, clock.Add(5*time.Minute))
			}
			return
		}
	}
	t.Fatalf("api-key-1 not found in summaries: %+v", summaries)
}

func TestRouterEnforcesSubagentReserveAcrossTier1AndTier2(t *testing.T) {
	remaining := map[string]int{"anthropic": 8, "openrouter": 9, "openai": 55}
	router, plan := newReserveRouterFixture(t, remaining)
	var opened []string
	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		opened = append(opened, target.Selector())
		return scriptedStream(ctx, model.TextDelta{Text: target.Provider}, model.Done{StopReason: "stop"}), nil
	}

	subPlan := plan
	subPlan.Role = "subagent"
	assertRouterOutcome(t, router, subPlan, opener, fallback.Outcome{ServingProvider: "openai", IsFallback: true})
	if strings.Join(opened, ",") != "openai/gpt-6.1-sol" {
		t.Fatalf("subagent opened %v, want only unreserved openai", opened)
	}

	opened = nil
	leadPlan := plan
	leadPlan.Role = "default"
	assertRouterOutcome(t, router, leadPlan, opener, fallback.Outcome{ServingProvider: "anthropic", IsFallback: false})

	opened = nil
	remaining["openai"] = 5
	_, err := router.Execute(t.Context(), subPlan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	if err == nil || !strings.Contains(err.Error(), "reserved-for-lead") || len(opened) != 0 {
		t.Fatalf("subagent when all reserved = (%v, opened=%v), want reserved-for-lead exhaustion with 0 opens", err, opened)
	}

	zero := 0
	subPlan.ReservePct = &zero
	assertRouterOutcome(t, router, subPlan, opener, fallback.Outcome{ServingProvider: "anthropic", IsFallback: false})
}

func newReserveRouterFixture(t *testing.T, remaining map[string]int) (*fallback.Router, fallback.Plan) {
	t.Helper()
	credPool := pool.New(pool.Options{
		Store:      seedFallbackStore(t),
		ReservePct: 10,
		RemainingPct: func(provider, _ string) (int, bool) {
			pct, ok := remaining[provider]
			return pct, ok
		},
	})
	plan := fallback.Plan{
		SessionID: "sess-reserve",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages"},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "openrouter", Model: "claude-opus-5-5", Wire: "chat-completions"},
		},
		FallbackChain: []fallback.Candidate{
			{Provider: "openai", Model: "gpt-6.1-sol", Wire: "openai-responses"},
		},
	}
	return fallback.NewRouter(credPool), plan
}

func assertRouterOutcome(t *testing.T, router *fallback.Router, plan fallback.Plan, opener fallback.StreamOpener, want fallback.Outcome) {
	t.Helper()
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	if err != nil || outcome.ServingProvider != want.ServingProvider || outcome.IsFallback != want.IsFallback {
		t.Fatalf("outcome = (%+v, %v), want provider=%s fallback=%v", outcome, err, want.ServingProvider, want.IsFallback)
	}
}

type transientNetErr struct{}

func (transientNetErr) Error() string   { return "connection reset by peer" }
func (transientNetErr) Timeout() bool   { return true }
func (transientNetErr) Temporary() bool { return true }

var _ net.Error = transientNetErr{}

func transientPreDeltaOpener(attempts *int) func(context.Context, fallback.Candidate, pool.Lease, model.Request) (model.Stream, error) {
	replies := [][]model.Event{
		{model.Error{Status: http.StatusServiceUnavailable, Err: &model.HTTPError{Status: http.StatusServiceUnavailable, Err: errors.New("503")}}},
		{model.Error{Status: http.StatusRequestTimeout, Err: &model.HTTPError{Status: http.StatusRequestTimeout, Err: errors.New("408")}}},
		{model.Error{Err: transientNetErr{}}},
		{model.TextDelta{Text: "recovered"}, model.Done{StopReason: "stop"}},
	}
	return func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		idx := *attempts
		*attempts++
		return scriptedStream(ctx, replies[min(idx, len(replies)-1)]...), nil
	}
}

func TestRouterRetriesPreDeltaTransientErrorsAndStopsPostDelta(t *testing.T) {
	store := seedFallbackStore(t)
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	attempts := 0
	plan := fallback.Plan{Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"}}
	var got string
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: transientPreDeltaOpener(&attempts),
		Sleep: func(context.Context, time.Duration) error {
			return nil
		},
		Emit: func(e model.Event) {
			if d, ok := e.(model.TextDelta); ok {
				got += d.Text
			}
		},
	})
	if err != nil || got != "recovered" || attempts != 4 || outcome.ServingProvider != "anthropic" {
		t.Fatalf("pre-delta transient retry = (%+v, %v) text=%q attempts=%d, want 4 attempts and recovered", outcome, err, got, attempts)
	}

	postAttempts := 0
	_, postErr := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			postAttempts++
			return scriptedStream(ctx, model.TextDelta{Text: "partial"}, model.Error{Status: http.StatusServiceUnavailable, Err: errors.New("503")}), nil
		},
	})
	if postErr == nil || postAttempts != 1 {
		t.Fatalf("post-delta 503 = (%v, attempts=%d), want failure in 1 attempt", postErr, postAttempts)
	}
}

func TestRouterExhaustionPreservesStructuredOverflowModelError(t *testing.T) {
	store := seedFallbackStore(t)
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	overflowBody := []byte(`{"error":{"code":"context_length_exceeded","message":"prompt too long"}}`)
	plan := fallback.Plan{
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-6.1-sol"}},
	}
	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		if target.Provider == "anthropic" {
			return scriptedStream(ctx, model.Error{
				Status:  http.StatusBadRequest,
				Body:    overflowBody,
				Err:     errors.New("anthropic overflow"),
				Message: "anthropic overflow",
			}), nil
		}
		return scriptedStream(ctx, model.Error{
			Status:  http.StatusTooManyRequests,
			Body:    []byte(`{"error":{"type":"rate_limit_error"}}`),
			Err:     errors.New("openai rate limit"),
			Message: "openai rate limit",
		}), nil
	}
	_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	exhausted, ok := errors.AsType[*fallback.ExhaustedError](err)
	if !ok {
		t.Fatalf("Execute err = %v, want *fallback.ExhaustedError", err)
	}
	if len(exhausted.Failures) != 2 || exhausted.Failures[0].Failure.Status != http.StatusBadRequest {
		t.Fatalf("exhausted failures = %+v, want 2 failures with primary status 400", exhausted.Failures)
	}
	got := exhausted.ModelError()
	if got.Status != http.StatusBadRequest || string(got.Body) != string(overflowBody) {
		t.Fatalf("ModelError() = status:%d body:%q, want 400 / %q", got.Status, got.Body, overflowBody)
	}
	if verdict := model.Classify(got.Status, got.Body); verdict != model.Overflow {
		t.Fatalf("Classify = %v, want Overflow", verdict)
	}
}

func TestRouterClearsEffortWhenFallbackCapabilitiesUnknown(t *testing.T) {
	store := seedFallbackStore(t)
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	var seenUnknown, seenClamped string
	planUnknown := fallback.Plan{
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium", "high"}},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "plain-chat", Wire: "chat-completions"}},
	}
	_, err := router.Execute(t.Context(), planUnknown, model.Request{Model: "claude-opus-5-5", Reasoning: "high"}, fallback.Callbacks{
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, req model.Request) (model.Stream, error) {
			if target.Provider == "anthropic" {
				return scriptedStream(ctx, model.Error{Status: http.StatusTooManyRequests, Err: errors.New("429")}), nil
			}
			seenUnknown = req.Reasoning
			return scriptedStream(ctx, model.TextDelta{Text: "ok"}, model.Done{StopReason: "stop"}), nil
		},
	})
	if err != nil {
		t.Fatalf("unknown-capability fallback Execute: %v", err)
	}
	if seenUnknown != "" {
		t.Fatalf("unknown-capability fallback reasoning = %q, want empty", seenUnknown)
	}

	store2 := seedFallbackStore(t)
	router2 := fallback.NewRouter(pool.New(pool.Options{Store: store2}))
	planClamped := fallback.Plan{
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium", "high"}},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-mini", Wire: "openai-responses", Efforts: []string{"low"}}},
	}
	_, err = router2.Execute(t.Context(), planClamped, model.Request{Model: "claude-opus-5-5", Reasoning: "high"}, fallback.Callbacks{
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, req model.Request) (model.Stream, error) {
			if target.Provider == "anthropic" {
				return scriptedStream(ctx, model.Error{Status: http.StatusTooManyRequests, Err: errors.New("429")}), nil
			}
			seenClamped = req.Reasoning
			return scriptedStream(ctx, model.TextDelta{Text: "ok"}, model.Done{StopReason: "stop"}), nil
		},
	})
	if err != nil {
		t.Fatalf("known-capability fallback Execute: %v", err)
	}
	if seenClamped != "low" {
		t.Fatalf("known-capability fallback reasoning = %q, want low", seenClamped)
	}
}
