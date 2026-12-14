package app

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSmolCheckNeverProbesUnrelatedModels(t *testing.T) {
	for _, tc := range []struct {
		name, preset, role, head string
		wantMessage              string
		requests                 []string
	}{
		{"no tier", "", "", "", "The decision model is unavailable. Check your connection or select another model", nil},
		{"missing preset head", "review", "", "", "No smol model is configured. Set roles.smol or select a preset with a smol model", nil},
		{"role overrides missing head", "review", "local/probe", "", "", []string{"probe"}},
		{"preset head", "review", "", "local/probe", "", []string{"probe"}},
		{"unusable role overrides preset", "review", "local/missing", "local/probe", "The decision model is unavailable. Check your connection or select another model", []string{"missing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &judgeCatalog{models: `{"data":[{"id":"probe"}]}`, answers: []string{"probe"}, configure: func(cfg *config.Config) {
				cfg.Model = "local/probe"
				cfg.Preset = tc.preset
				cfg.Presets = map[string]config.PresetSpec{"review": {Default: "local/workhorse", Smol: tc.head}}
			}}
			j := catalog.judges(t, "llm:smol", tc.role)
			conn := decisionRPC(t, j.roles.current())
			var got rpc.DeciderCheckResponse
			if err := conn.Call(t.Context(), rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: "llm:smol"}, &got); err != nil {
				t.Fatal(err)
			}
			wantOK := tc.wantMessage == ""
			if got.OK != wantOK || (got.Error == nil) != wantOK {
				t.Fatalf("smol check = %+v, want ready %t", got, wantOK)
			}
			if got.Error != nil && got.Error.Message != tc.wantMessage {
				t.Fatalf("smol check message = %q, want %q", got.Error.Message, tc.wantMessage)
			}
			catalog.requireRequests(t, false, tc.requests...)
		})
	}
}

func TestHostedDecisionDeclineOffersExactDirectSelection(t *testing.T) {
	for _, tc := range []struct{ model, key, want string }{
		{"typesafe/jev-1.14", "test", "decisions:typesafe/jev-1.14 or decisions:typesafe/jev-latest"},
		{"typesafe/jev-1.14", "", ""},
		{"other/jev-1.14", "test", ""},
	} {
		t.Run(tc.model+tc.key, func(t *testing.T) {
			catalog := &judgeCatalog{}
			j := catalog.judges(t, "decisions:openrouter/"+tc.model, "")
			t.Setenv("TYPESAFE_API_KEY", tc.key)
			got, err := j.decider().Decide(t.Context(), agent.Action{})
			if err != nil || got.Allow {
				t.Fatalf("decision = %+v, error = %v, want decline", got, err)
			}
			assertDecisionLogin(t, got.Reason, "openrouter", tc.want)
		})
	}
}
