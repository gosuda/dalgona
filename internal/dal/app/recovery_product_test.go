package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
)

func TestRecoveryNeverTargetsOtherProductHome(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		t.Run(string(product), func(t *testing.T) {
			store, err := auth.Load(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			creds := newCredentials(store, product, nil)
			t.Cleanup(creds.close)
			creds.baseURLs = map[string]string{"anthropic": server.URL, "muse-code": server.URL}
			plan := fallback.Plan{Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"}}
			_, failure := creds.ensureRouter(config.Config{}).Execute(t.Context(), plan, model.Request{}, fallback.Callbacks{})
			want := "recover: " + string(product) + " login anthropic"
			if failure == nil || !strings.Contains(failure.Error(), want) {
				t.Errorf("exhaustion: %v, want %q", failure, want)
			}
			checkProviderLoginCommands(t, creds, product)
		})
	}
}

func checkProviderLoginCommands(t *testing.T, creds *credentials, product config.Product) {
	t.Helper()
	for id, key := range map[string]string{"anthropic": "", "muse-code": "invalid"} {
		provider, buildErr := buildProvider(providerBuildSpec{id: id, creds: creds, lease: &pool.Lease{Bearer: key}})
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		_, listErr := provider.Models(t.Context())
		command := string(product) + " login " + id
		if listErr == nil || !strings.Contains(listErr.Error(), command) {
			t.Errorf("%s: %v, want %q", id, listErr, command)
		}
	}
}
