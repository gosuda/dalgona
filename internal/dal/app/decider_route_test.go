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
		{"previous OpenRouter selection", "jev-1.14", "test", "run dal login typesafe or select decisions:openrouter/typesafe/jev-1.14"},
		{"no credentials", "jev-1.14", "", "run dal login typesafe"},
		{"different model", "jev-latest", "test", "run dal login typesafe"},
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
			if err != nil || got.Allow || !strings.HasSuffix(got.Reason, tc.want) {
				t.Fatalf("decision = %+v, error = %v, want decline ending in %q", got, err, tc.want)
			}
		})
	}
}
