package fallback_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	model "github.com/gosuda/dalgona/llm"
)

func TestCacheSafeFallbackCannotChangeHeldPrimaryEffort(t *testing.T) {
	router := fallback.NewRouter(pool.New(pool.Options{Store: seedFallbackStore(t)}))
	plan := fallback.Plan{
		SessionID:     "held",
		Primary:       fallback.Candidate{Provider: "openai", Model: "gpt-6-pro", Wire: "openai-responses", Efforts: []string{"low", "high"}},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-6.1-sol", Wire: "openai-responses", Efforts: []string{"low", "medium"}}},
		RevertPolicy:  fallback.RevertCooldownExpiry,
	}
	req := model.Request{Model: plan.Primary.Model, Reasoning: "high", Messages: []model.Message{{Role: "user"}}}
	var attempts []model.Request
	cb := fallback.Callbacks{SkipTransientRetry: true, Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, got model.Request) (model.Stream, error) {
		attempts = append(attempts, got)
		if len(attempts) == 1 {
			return scriptedStream(ctx, model.Error{Status: http.StatusServiceUnavailable, Err: errors.New("overloaded")}), nil
		}
		return scriptedStream(ctx, model.Done{StopReason: "stop"}), nil
	}}
	for range 2 {
		if _, err := router.Execute(t.Context(), plan, req, cb); err != nil {
			t.Fatal(err)
		}
		req.Messages = append(req.Messages, model.Message{Role: "assistant"}, model.Message{Role: "user"})
	}
	if len(attempts) != 3 {
		t.Fatalf("expected primary, fallback, primary, got %v", attempts)
	}
	checkEffortHistory(t, attempts[0], "gpt-6-pro", "high", model.EffortPlan{})
	checkEffortHistory(t, attempts[1], "gpt-6.1-sol", "medium", model.EffortPlan{})
	checkEffortHistory(t, attempts[2], "gpt-6-pro", "high", model.EffortPlan{})
}

func TestFallbackDoesNotLeakOrErasePrimaryAutoEffortHistory(t *testing.T) {
	for _, target := range []string{"gpt-6.1-sol", "gpt-6-pro"} {
		t.Run(target, func(t *testing.T) { checkAutoEffortHop(t, target) })
	}
}

func checkAutoEffortHop(t *testing.T, target string) {
	router := fallback.NewRouter(pool.New(pool.Options{Store: seedFallbackStore(t)}))
	plan := fallback.Plan{
		SessionID: "effort-hop",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages", Efforts: []string{"low", "medium", "high"}},
		FallbackChain: []fallback.Candidate{
			{Provider: "openai", Model: target, Wire: "openai-responses", Efforts: []string{"low", "medium"}},
		},
		RevertPolicy: fallback.RevertCooldownExpiry,
	}
	req := model.Request{
		Model: plan.Primary.Model, Reasoning: "high",
		Messages:   []model.Message{{Role: "user"}, {Role: "assistant"}, {Role: "user"}},
		EffortPlan: model.EffortPlan{Initial: "low", Changes: map[int]string{2: "high"}},
	}
	var attempts []model.Request
	cb := fallback.Callbacks{SkipTransientRetry: true, Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, got model.Request) (model.Stream, error) {
		attempts = append(attempts, got)
		if len(attempts) == 1 {
			return scriptedStream(ctx, model.Error{Status: http.StatusServiceUnavailable, Err: errors.New("overloaded")}), nil
		}
		return scriptedStream(ctx, model.Done{StopReason: "stop"}), nil
	}}
	if _, err := router.Execute(t.Context(), plan, req, cb); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 {
		t.Fatalf("expected primary then fallback, got %+v", attempts)
	}
	checkEffortHistory(t, attempts[0], plan.Primary.Model, "high", model.EffortPlan{Initial: "low", Changes: map[int]string{2: "high"}})
	checkEffortHistory(t, attempts[1], target, "medium", model.EffortPlan{})
	req.Messages = append(req.Messages, model.Message{Role: "assistant"}, model.Message{Role: "user"})
	req.Reasoning = "medium"
	req.EffortPlan.Changes[4] = "medium"
	if _, err := router.Execute(t.Context(), plan, req, cb); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 3 {
		t.Fatalf("expected return to primary, got %+v", attempts)
	}
	checkEffortHistory(t, attempts[2], plan.Primary.Model, "medium", model.EffortPlan{Initial: "low", Changes: map[int]string{2: "high", 4: "medium"}})
}

func checkEffortHistory(t *testing.T, got model.Request, modelID, level string, plan model.EffortPlan) {
	t.Helper()
	if got.Model != modelID || got.Reasoning != level || got.EffortPlan.Initial != plan.Initial || !maps.Equal(got.EffortPlan.Changes, plan.Changes) {
		t.Fatalf("%s: want effort %s and plan %+v, got %s effort %s and plan %+v", modelID, level, plan, got.Model, got.Reasoning, got.EffortPlan)
	}
}
