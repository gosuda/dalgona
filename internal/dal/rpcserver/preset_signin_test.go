package rpcserver

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPresetSignInGuidance(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	r.cfg.ProviderIDs = nil
	reopen(t, r)
	c := r.connect()
	res := c.call(rpc.MethodPresetSet, rpc.PresetSetParams{Name: config.PresetBalanced, Scope: rpc.PresetScopeGlobal})
	if res.Error == nil {
		t.Fatal("Balanced applied without a provider")
	}
	data, ok := rpc.ErrorDataOf(res.Error)
	if !ok || data.Kind != rpc.ErrorUnavailable || data.Stage != "signin" || !strings.Contains(res.Error.Message, "/login anthropic") {
		t.Fatalf("first-run Balanced selection = %v, data = %+v, want sign-in for anthropic", res.Error, data)
	}
}
