package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeciderListAllowsSmolAliasWithoutLoginTarget(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	var list rpc.DeciderListResponse
	r.connect().ok(rpc.MethodDeciderList, struct{}{}, &list)
	smol := list.Candidates[len(list.Candidates)-1]
	if smol.Spec != "llm:smol" || smol.Provider != "" || !smol.Authenticated {
		t.Fatalf("Smol must be selectable without a login target: %+v", smol)
	}
}
