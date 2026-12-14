package state

import (
	"context"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func effortWrite(effort string) Call {
	call := RoleSetCall(CallID("composer-setting-"+effort), "local", rpc.RoleSetParams{ThreadID: localThread.Thread, Scope: rpc.PresetScopeThread, Role: rpc.PresetRoleDefault, Effort: effort})
	call.Selector = &SelectorWrite{Draft: DraftKey{Window: "w1", Endpoint: "local", Thread: localThread.Thread}, Setting: rpc.MethodRoleSet, Done: make(chan error, 1)}
	return call
}

func TestSelectorStopsOlderEffortOverwritingLatest(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		statusBandHandlers(p)
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		settled(p)
		before := len(p.calls(methodConfigRead))
		release := make(chan struct{})
		p.handle(rpc.MethodRoleSet, func(_ context.Context, c portCall) (any, error) {
			params, _ := c.params.(rpc.RoleSetParams)
			if params.Effort == "high" {
				<-release
			}
			return rpc.RoleSetResult{ThreadID: params.ThreadID, Scope: params.Scope, Role: params.Role, Effort: params.Effort}, nil
		})
		p.owner.Submit(effortWrite("high"))
		settled(p)
		p.owner.Submit(effortWrite("medium"))
		p.owner.Submit(effortWrite("low"))
		settled(p)
		n := len(p.calls(rpc.MethodRoleSet))
		close(release)
		if got := threadView(t, p, localThread).Effort; got != "low" || n != 1 || len(p.calls(rpc.MethodRoleSet)) != 2 {
			t.Fatalf("older effort raced latest: %d simultaneous writes, final effort %q", n, got)
		}
		if reads := p.calls(methodConfigRead)[before:]; len(reads) != 1 || reads[0].link.Endpoint != "local" {
			t.Fatalf("latest effort must refresh only its endpoint once: %+v", reads)
		}
	})
}

func TestSelectorCompletionSurvivesSlotEviction(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		statusBandHandlers(p)
		p.handle(rpc.MethodRoleSet, func(context.Context, portCall) (any, error) {
			return nil, &rpc.RPCError{Code: -32602, Message: "effort refused"}
		})
		write := effortWrite("high")
		p.owner.Submit(write)
		settled(p)
		for i := range finishedSlotLimit {
			p.owner.Submit(Call{ID: CallID(fmt.Sprint(i)), Endpoint: "local", Method: methodModelList})
		}
		v := settled(p)
		if _, ok := v.Call(write.ID); ok {
			t.Fatal("completed selector kept a slot")
		}
		select {
		case err := <-write.Selector.Done:
			if err == nil {
				t.Fatal("unread selector failure lost to finished slot eviction")
			}
		default:
			t.Fatal("no selector completion")
		}
	})
}
