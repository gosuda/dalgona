package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestRoleSetContradictoryResetCannotEraseThreadAutoOrShadowGlobalEffort(t *testing.T) {
	_, c, id := newPresetTestRig(t)
	for _, role := range []string{"default", "slow", "smol", "advisor"} {
		t.Run(role, func(t *testing.T) {
			checkContradictoryReset(t, c, id, role)
		})
	}
}

func checkContradictoryReset(t *testing.T, c *wireClient, id, role string) {
	t.Helper()
	global := rpc.RoleSetParams{Scope: "global", Role: role, Model: "openai/gpt-test", Effort: "high"}
	c.ok("dalgona/role/set", global, nil)
	local := rpc.RoleSetParams{Scope: "thread", ThreadID: id, Role: role, Effort: "auto"}
	var set rpc.RoleSetResult
	c.ok("dalgona/role/set", local, &set)
	if set.Inherited || set.Effort != "auto" {
		t.Fatalf("thread override before reset: %+v", set)
	}
	local.Reset = true
	bad := c.call("dalgona/role/set", local)
	if bad.Error == nil || bad.Error.Code != rpc.CodeInvalidParams {
		t.Fatalf("reset with auto: want invalid params, got %+v", bad)
	}
	list := callPresetListValidated(t, c, map[string]any{"threadId": id})
	if got := list.Roles[role]; got.Inherited || got.Effort != "auto" {
		t.Fatalf("refused reset erased auto: %+v", got)
	}
	local.Effort = ""
	var reset rpc.RoleSetResult
	c.ok("dalgona/role/set", local, &reset)
	if !reset.Inherited || reset.Effort != "high" {
		t.Fatalf("reset did not restore global high: %+v", reset)
	}
}
