package app

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestChatDeciderRejectedKey(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			checkRejectedChatKey(t, status)
		})
	}
}

func checkRejectedChatKey(t *testing.T, status int) {
	t.Helper()
	const key = "local-rejected-test-credential"
	t.Setenv("LOCAL_KEY", key)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"invalid_api_key","message":"invalid api key %s"}}`, key)
	}))
	t.Cleanup(server.Close)
	cfg := config.Config{
		Home:            t.TempDir(),
		Product:         config.ProductDalgona,
		ApprovalDecider: config.ApprovalDeciderConfig{Decider: "llm:local/judge-model"},
		Providers: map[string]config.ProviderSpec{
			"local": {BaseURL: server.URL, APIKeyEnv: "LOCAL_KEY"},
		},
	}
	store, err := auth.NewWithPatterns(cfg.Home, nil)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	creds := newCredentials(store, cfg.Product, slog.New(slog.NewTextHandler(&log, nil)))
	j, err := newJudges(t.Context(), cfg, creds, &roleResolver{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.decider().Decide(t.Context(), agent.Action{})
	if err != nil || got.Allow || got.Reason != "declined by decider local/judge-model: credential rejected, sign in again with /login local" {
		t.Errorf("decision = %+v, error = %v", got, err)
	}
	if !strings.Contains(log.String(), "invalid api key") || strings.Contains(log.String(), key) {
		t.Errorf("expected masked provider detail in log: %q", log.String())
	}
}
