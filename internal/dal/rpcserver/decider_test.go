package rpcserver

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeciderCheckTimesOutDuringCredentialRefresh(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	r := newRig(t, config.ApprovalAuto)
	s := server{host: r.host}
	store := r.host.Auth()
	cred := auth.Credential{Type: "api_key", Key: "decision-test"}
	if err := store.SetCredential("typesafe", cred); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var check rpc.DeciderCheckResponse
	var checkErr error
	_, err := store.RefreshSlotUnderLock(t.Context(), "typesafe", cred.IdentityKey(), func(ctx context.Context, current auth.Credential) (auth.Credential, bool, error) {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		go func() {
			defer close(done)
			raw, err := s.deciderCheck(ctx, []byte(`{"spec":"decisions:typesafe/jev-latest"}`))
			checkErr = errors.Join(err, json.Unmarshal(raw, &check))
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("decider check waited for credential refresh past its deadline")
		}
		return current, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if checkErr != nil || check.OK || check.Error == nil || check.Error.Kind != "timeout" {
		t.Fatalf("expected timeout during refresh, got %+v, %v", check, checkErr)
	}
}

func TestDeciderSmolRecognizesMixedCaseProviderEnv(t *testing.T) {
	t.Setenv("LOCAL_JUDGE_KEY", "decision-test")
	r := newRig(t, config.ApprovalAuto)
	s := server{host: r.host}
	cfg := r.host.Config()
	cfg.Roles.Smol = "LOCAL/chosen"
	cfg.Providers = map[string]config.ProviderSpec{"local": {APIKeyEnv: "LOCAL_JUDGE_KEY"}}
	got := s.smolCandidate(t.Context(), cfg, nil)
	if got.Provider != "local" || !got.Authenticated {
		t.Fatalf("smol missed configured environment credential: %+v", got)
	}
}

func TestDeciderAutomaticSelectionOnlyUsesTrustedDefaults(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	for _, tc := range []struct{ provider, want string }{
		{"subq", "llm:smol"},
		{"openrouter", "decisions:openrouter/typesafe/jev-1.14"},
		{"typesafe", "decisions:typesafe/jev-latest"},
	} {
		if err := r.host.Auth().SetAPIKey(tc.provider, "decision-test"); err != nil {
			t.Fatal(err)
		}
		var list rpc.DeciderListResponse
		c.ok(rpc.MethodDeciderList, struct{}{}, &list)
		if list.Selected != "" || list.Resolved != tc.want || list.Candidates[len(list.Candidates)-1].Spec != "llm:smol" {
			t.Fatalf("wrong automatic route after signing in to %s: %+v", tc.provider, list)
		}
		requireAuthenticatedCandidate(t, list.Candidates, tc.provider)
	}
}

func requireAuthenticatedCandidate(t *testing.T, rows []rpc.DeciderCandidate, provider string) {
	t.Helper()
	for _, row := range rows {
		if row.Provider == provider && row.Authenticated {
			return
		}
	}
	t.Fatalf("stored credential not recognized for %s", provider)
}

func TestDeciderWritesOnlyThroughDedicatedSetter(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	const spec = "decisions:openrouter/typesafe/jev-1.14"
	var list rpc.DeciderListResponse
	c.ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: spec}, &list)
	if list.Selected != spec || list.Resolved != spec {
		t.Fatalf("saved and resolved selections disagree: %+v", list)
	}
	rejectIndirectDeciderWrites(t, c, r, spec)
	var settings rpc.SettingsReadResponse
	c.ok("dalgona/settings/read", struct{}{}, &settings)
	for _, row := range settings.Settings {
		if strings.Contains(strings.ToLower(row.Key), "decider") {
			t.Fatalf("unexpected decider setting %q", row.Key)
		}
	}
	c.ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{}, &list)
	if list.Selected != "" || r.host.Config().ApprovalDecider.Decider != "" {
		t.Fatal("empty selection failed to restore automatic routing")
	}
}

func rejectIndirectDeciderWrites(t *testing.T, c *wireClient, r *rig, spec string) {
	t.Helper()
	edit := map[string]string{"keyPath": "approval_decider.decider", "value": "llm:smol", "mergeStrategy": "replace"}
	for _, tc := range []struct {
		method string
		params any
	}{
		{"config/value/write", edit},
		{"config/batchWrite", map[string]any{"edits": []map[string]string{edit}}},
		{rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "decisions:madeup/model"}},
		{rpc.MethodDeciderSet, struct{}{}},
		{rpc.MethodDeciderSet, map[string]any{"spec": nil}},
	} {
		res := c.call(tc.method, tc.params)
		if res.Error == nil || res.Error.Code != -32602 || r.host.Config().ApprovalDecider.Decider != spec {
			t.Fatalf("%s did not reject invalid write atomically: %+v", tc.method, res.Error)
		}
	}
}

func TestDeciderCheckDoesNotFallBackWhenSignInIsMissing(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	c.ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "decisions:typesafe/jev-latest"}, nil)
	var check rpc.DeciderCheckResponse
	c.ok(rpc.MethodDeciderCheck, rpc.DeciderCheckParams{}, &check)
	if check.OK || check.Error == nil || check.Error.Kind != "signin" || check.Model != "typesafe/jev-latest" {
		t.Fatalf("missing credentials masked by another judge: %+v", check)
	}
}

func TestAuthWorkersAIRejectsPartialAccountPairsBeforeStorage(t *testing.T) {
	stubDecisionLogin(t)
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "")
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	const id = "cloudflare-workers-ai"
	const account = "0123456789abcdef0123456789abcdef"
	for _, invalid := range []string{"only-token", "bad:api-token", strings.ToUpper(account) + ":test", account + ":"} {
		tx := startAPIKeyLogin(t, c, id)
		got := submitAPIKeyLogin(t, c, tx.TransactionID, invalid)
		if got.Error != "Enter the account ID, a colon, then the API token" {
			t.Fatalf("malformed Workers AI key message = %q", got.Error)
		}
		if got.State != rpc.AuthStateFailed || providerSignedIn(t, c, id) {
			t.Fatalf("malformed Workers AI credential was not rejected: %+v", got)
		}
	}
	tx := startAPIKeyLogin(t, c, id)
	got := submitAPIKeyLogin(t, c, tx.TransactionID, account+":test-token")
	if got.State != rpc.AuthStateSucceeded || !providerSignedIn(t, c, id) || providerSignedIn(t, c, "cloudflare") {
		t.Fatalf("Workers AI sign-in leaked into runner state: %+v", got)
	}
}

func TestDeciderCheckOffersSignedInJevRoute(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	const direct = "decisions:typesafe/jev-latest"
	const hosted = "decisions:openrouter/typesafe/jev-1.14"
	for _, tc := range []struct{ spec, provider, alternate, want string }{
		{direct, "typesafe", "openrouter", hosted},
		{hosted, "openrouter", "typesafe", direct},
		{"decisions:typesafe/jev-1.13", "typesafe", "openrouter", ""},
		{direct, "typesafe", "subq", ""},
	} {
		msg := missingCredentialMessage(t, tc.spec, tc.alternate)
		if !strings.Contains(msg, "not signed in") {
			t.Errorf("missing credential: %q", msg)
		}
		if !strings.Contains(msg, "/login "+tc.provider) || !strings.Contains(msg, tc.want) || tc.want == "" && strings.Contains(msg, "decisions:") {
			t.Errorf("%s with %s signed in: %q, want login and route %q", tc.spec, tc.alternate, msg, tc.want)
		}
	}
}

func missingCredentialMessage(t *testing.T, spec, alternate string) string {
	t.Helper()
	r := newRig(t, config.ApprovalAuto)
	if err := r.host.Auth().SetAPIKey(alternate, "decision-test"); err != nil {
		t.Fatal(err)
	}
	var got rpc.DeciderCheckResponse
	r.connect().ok(rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: spec}, &got)
	if got.OK || got.Error == nil || got.Error.Kind != "signin" {
		t.Fatalf("%s: expected sign-in failure, got %+v", spec, got)
	}
	return got.Error.Message
}

func TestDeciderCheckFailureGivesRecoveryAction(t *testing.T) {
	for _, tc := range []struct {
		err    error
		action string
	}{
		{context.DeadlineExceeded, "try again"},
		{decide.ErrAnswer, "select another model"},
		{errors.New("offline"), "check your connection"},
	} {
		got := deciderFailure(tc.err)
		if !strings.Contains(strings.ToLower(got.Message), tc.action) {
			t.Errorf("%s missing action %q: %q", got.Kind, tc.action, got.Message)
		}
	}
}

func TestDeciderCheckConnectionFailureKeepsGenericMessage(t *testing.T) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), "tcp", "127.0.0.1:0")
	if err == nil {
		t.Fatalf("unexpected connection to port zero, close error: %v", conn.Close())
	}
	got := deciderFailure(err)
	if got.Kind != "network" || got.Message != "The decision model is unavailable. Check your connection or select another model" {
		t.Fatalf("connection failure: %+v", got)
	}
}

func TestDeciderRejectedCredentialRequiresReplacement(t *testing.T) {
	for _, status := range []int{401, 403} {
		got := deciderFailure(&decide.HTTPError{Status: status, Body: "private"})
		if !strings.Contains(got.Message, "rejected") || !strings.Contains(got.Message, "again with /login") {
			t.Errorf("HTTP %d: %q", status, got.Message)
		}
	}
}

func TestDeciderCheckKindsHideProviderErrorBodies(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{context.DeadlineExceeded, "timeout"},
		{auth.ErrNoCredential, "signin"},
		{&decide.HTTPError{Status: 403, Body: "private"}, "signin"},
		{&decide.HTTPError{Status: 429, Body: "private"}, "rate"},
		{decide.ErrRefusal, "answer"},
		{errors.New("private"), "network"},
	} {
		got := deciderFailure(tc.err)
		if got.Kind != tc.kind || strings.Contains(got.Message, "private") {
			t.Fatalf("misclassified or leaked %s failure: %+v", tc.kind, got)
		}
	}
}
