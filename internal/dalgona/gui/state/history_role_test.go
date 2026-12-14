package state

import (
	"context"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestOlderHistoryCutCannotEraseSuccessfulRoleWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial string
		writes  []string
	}{
		{"new value", "", []string{"high"}},
		{"same value", "high", []string{"high"}},
		{"change back", "high", []string{"medium", "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				checkHistoryRoleWrites(t, p, tc.initial, tc.writes)
			})
		})
	}
}

func checkHistoryRoleWrites(t *testing.T, p *fakePort, initial string, writes []string) {
	statusBandHandlers(p)
	p.handle(rpc.MethodRoleSet, func(_ context.Context, c portCall) (any, error) {
		params, _ := c.params.(rpc.RoleSetParams)
		return rpc.RoleSetResult{Scope: rpc.PresetScopeThread, ThreadID: localThread.Thread, Role: rpc.PresetRoleDefault, Effort: params.Effort}, nil
	})
	p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
	settled(p)
	write := func(effort string) {
		t.Helper()
		p.owner.Submit(effortWrite(effort))
		if got := threadView(t, p, localThread).Effort; got != effort {
			t.Fatalf("role write returned effort %q, want %q", got, effort)
		}
	}
	if initial != "" {
		write(initial)
	}
	open := holdSandboxReply(p, methodOpen)
	p.owner.Submit(Refresh{Thread: localThread})
	if !threadView(t, p, localThread).Opening {
		t.Fatal("replacement history did not start")
	}
	for _, effort := range writes {
		write(effort)
	}
	if got := finishSandboxHistoryOpen(t, p, open, "0").Effort; got != "high" {
		t.Fatalf("older history cut replaced saved high effort with %q", got)
	}
}
