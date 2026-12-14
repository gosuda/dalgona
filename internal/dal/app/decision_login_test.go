package app

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type offlineDecisionVendor struct{}

func (offlineDecisionVendor) RoundTrip(req *http.Request) (*http.Response, error) {
	_ = req.Body.Close()
	return nil, errors.New("offline")
}

func TestDecisionKeyLoginChecksBeforeReplacing(t *testing.T) {
	restoreDefaultTransport(t)
	http.DefaultTransport = offlineDecisionVendor{}
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetAPIKey("typesafe", "previous"); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	env := CLIEnv{Stdin: strings.NewReader("candidate\n"), Stdout: &out}
	err = Login(t.Context(), store, "typesafe", env)
	if err == nil || !strings.Contains(err.Error(), "Try again") {
		t.Fatalf("missing recovery for unavailable check: %v", err)
	}
	slots, err := store.StoredSlots(t.Context(), "typesafe")
	if err != nil || len(slots) != 1 || slots[0].Key != "previous" {
		t.Fatal("failed check changed the existing key")
	}
}

func TestOpenRouterBrowserPromptExplainsSharedSignIn(t *testing.T) {
	var out strings.Builder
	env := CLIEnv{Stdout: &out}
	env.printLoginPrompt("openrouter", &rpc.AuthChallenge{AuthorizationURL: "https://example.invalid"})
	if !strings.Contains(out.String(), "chat and the decision model") || strings.Contains(out.String(), "API key:") {
		t.Fatalf("browser prompt: %q", out.String())
	}
}
