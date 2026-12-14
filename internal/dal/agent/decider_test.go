package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestDeciderDeclineNamesSignInProvider(t *testing.T) {
	for _, id := range []string{"typesafe/jev-latest", "openrouter/typesafe/jev-1.14"} {
		client := decide.NewDecisions(decide.DecisionsConfig{
			Model: id,
			Token: func(context.Context) (string, error) { return "", decide.ErrSignIn },
		})
		got, err := NewDecider(client, id, 0.9, config.ProductDal).Decide(t.Context(), Action{})
		provider, _, _ := strings.Cut(id, "/")
		if err != nil || got.Allow || !strings.Contains(got.Reason, "/login "+provider) {
			t.Errorf("%s decline = %+v, error = %v", id, got, err)
		}
	}
}

func TestDeciderInvalidScoreDeclinesWithRecovery(t *testing.T) {
	got, err := NewDecider(&stubAskClient{noul: 2}, "judge", 0.9, config.ProductDal).Decide(t.Context(), Action{})
	if err != nil || got.Allow || !strings.Contains(got.Reason, "out of range") || !strings.Contains(got.Reason, "Select another model") {
		t.Fatalf("invalid score: %+v, error = %v", got, err)
	}
}

type stubAskClient struct {
	noul  float64
	calls int
}

func (s *stubAskClient) Ask(_ context.Context, _ jsontext.Value, questions map[string]decide.Question) (decide.Result, error) {
	s.calls++
	out := make(map[string]decide.Answer, len(questions))
	for name := range questions {
		value := s.noul
		out[name] = decide.Answer{Noul: &value}
	}
	return decide.Result{Answers: out, Model: "stub-model"}, nil
}

func TestDeciderProbeIndependentOfApprovalScorer(t *testing.T) {
	want := decide.Spec{Adapter: decide.AdapterLLM, Model: "local/probe"}
	boom := errors.New("probe unavailable")
	h := &Host{}
	h.cfg.Decider = NewDecider(&stubAskClient{}, "approval", 0.9, config.ProductDalgona)
	h.cfg.PrimaryDecision = func(_ context.Context, spec decide.Spec) (decide.Client, error) {
		if spec != want {
			t.Fatalf("probe spec = %v, want %v", spec, want)
		}
		return nil, boom
	}
	if _, err := h.PrimaryDecisionClient(t.Context(), want); !errors.Is(err, boom) {
		t.Fatalf("probe error = %v, want %v", err, boom)
	}
}

type fallbackAskClient struct {
	noul float64
}

func (s fallbackAskClient) Ask(_ context.Context, _ jsontext.Value, questions map[string]decide.Question) (decide.Result, error) {
	out := make(map[string]decide.Answer, len(questions))
	for name := range questions {
		value := s.noul
		out[name] = decide.Answer{Noul: &value}
	}
	return decide.Result{Answers: out, Model: "smol-model", Fallback: "llm:primary: decisions: http 429: rate limited"}, nil
}

func TestDeciderNamesFallbackModel(t *testing.T) {
	for _, tc := range []struct {
		noul   float64
		verb   string
		scores string
	}{
		{0.95, "allowed", "reversible=0.95 serves_task=0.95"},
		{0.20, "declined", "reversible=0.2 serves_task=0.2"},
	} {
		d := NewDecider(fallbackAskClient{noul: tc.noul}, "llm:primary", 0.9, config.ProductDalgona)
		got, err := d.Decide(t.Context(), Action{Thread: "thread-x", Task: "ship it"})
		if err != nil {
			t.Fatalf("Decide at %v: %v", tc.noul, err)
		}
		if got.Allow != (tc.verb == "allowed") {
			t.Fatalf("score %v: Allow = %v", tc.noul, got.Allow)
		}
		if got.By != "decider:smol-model" {
			t.Fatalf("By = %q, want decider:smol-model", got.By)
		}
		want := tc.verb + " by decider smol-model (fallback from llm:primary: decisions: http 429: rate limited): " + tc.scores + " (threshold 0.9)"
		if got.Reason != want {
			t.Fatalf("Reason = %q, want %q", got.Reason, want)
		}
	}
}
