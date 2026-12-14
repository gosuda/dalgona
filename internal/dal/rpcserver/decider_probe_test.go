package rpcserver

import (
	"context"
	json "encoding/json/v2"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeciderTimeoutRetainsSelectionAndBoundsBlockedProbes(t *testing.T) {
	t.Setenv("TYPESAFE_API_KEY", "")
	r := newRig(t, config.ApprovalAuto)
	r.connect().ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "decisions:typesafe/jev-latest"}, nil)
	store := r.host.Auth()
	cred := auth.Credential{Type: "api_key", Key: "decision-test"}
	if err := store.SetCredential("typesafe", cred); err != nil {
		t.Fatal(err)
	}
	_, err := store.RefreshSlotUnderLock(t.Context(), "typesafe", cred.IdentityKey(), func(ctx context.Context, current auth.Credential) (auth.Credential, bool, error) {
		checkBlockedDeciderProbes(ctx, t, r)
		return current, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func checkBlockedDeciderProbes(ctx context.Context, t *testing.T, r *rig) {
	t.Helper()
	for i := range 3 {
		s := server{host: r.host}
		deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		raw, probeErr := s.deciderCheck(deadline, []byte(`{"spec":""}`))
		expired := deadline.Err() != nil
		cancel()
		var check rpc.DeciderCheckResponse
		if probeErr != nil || json.Unmarshal(raw, &check) != nil || check.Error == nil || check.Error.Kind != "timeout" {
			t.Errorf("expected timeout, got %s, %v", raw, probeErr)
			break
		}
		if check.Model != "typesafe/jev-latest" {
			t.Errorf("timeout lost resolved model: %q", check.Model)
		}
		if i > 0 && expired {
			t.Error("another check waited on the busy host until its own deadline")
		}
	}
}
