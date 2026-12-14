package app

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestDecisionDeclineOffersOnlySignedInRoutesForTheSameModel(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	for _, tc := range []struct{ name, model, routerKey, want string }{
		{"previous OpenRouter selection", "jev-1.14", "test", "decisions:openrouter/typesafe/jev-1.14"},
		{"no credentials", "jev-1.14", "", ""},
		{"default Jev", "jev-latest", "test", "decisions:openrouter/typesafe/jev-1.14"},
		{"different model", "jev-1.13", "test", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OPENROUTER_API_KEY", tc.routerKey)
			store, err := auth.Load(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Config{Product: config.ProductDal}
			cfg.ApprovalDecider.Decider = "decisions:typesafe/" + tc.model
			j, err := newJudges(t.Context(), cfg, newCredentials(store, cfg.Product, nil), &roleResolver{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := j.decider().Decide(t.Context(), agent.Action{Thread: "upgrade"})
			if err != nil || got.Allow {
				t.Fatalf("decision = %+v, error = %v, want decline", got, err)
			}
			assertDecisionLogin(t, got.Reason, "typesafe", tc.want)
		})
	}
}

func assertDecisionLogin(t *testing.T, reason, provider, alternate string) {
	t.Helper()
	if !strings.Contains(reason, "not signed in") || strings.Count(reason, "/login "+provider) != 1 ||
		!strings.Contains(reason, alternate) || alternate == "" && strings.Contains(reason, "decisions:") {
		t.Errorf("decline = %q, want one client login and alternate %q", reason, alternate)
	}
	for _, detail := range []string{"dal login", "dalgona login", "decide:", "auth:"} {
		if strings.Contains(reason, detail) {
			t.Errorf("decline %q exposed %q", reason, detail)
		}
	}
}
