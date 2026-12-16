package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestEndpointCopyCannotChangePublishedSandbox(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.mu.Lock()
		p.caps.Sandbox = &rpc.SandboxCapabilities{Backend: "landlock", Available: true}
		p.mu.Unlock()
		p.owner.Submit(Connect{Endpoint: "local"})
		first := settled(p)
		ep, ok := first.Endpoint("local")
		if !ok || !ep.Live {
			t.Fatal("no live local endpoint")
		}
		ep.Capabilities.Sandbox.Backend = "seatbelt"
		ep.Capabilities.Sandbox.Available = false

		p.owner.Submit(Connect{Endpoint: "box"})
		second := settled(p)
		for i, view := range []*View{first, second} {
			box, ok := view.Endpoint("box")
			if (ok && box.Live) != (i == 1) {
				t.Fatal("only the second view should show box connected")
			}
			local, ok := view.Endpoint("local")
			got := local.Capabilities.Sandbox
			if !ok || got.Backend != "landlock" || !got.Available {
				t.Errorf("view %d local sandbox = %+v (found=%v) after editing copy to %+v, want available landlock",
					i, got, ok, ep.Capabilities.Sandbox)
			}
		}
	})
}
