//go:build gui

package panel

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestHostileServerLateStartCancelsOnlyOnClosedEndpoint(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf("remote", "remote", client.PhaseConnected))
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: "remote"}})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	h.choose("ChatGPT Signed in")
	h.click("Continue")
	start := h.call(rpc.MethodAuthStart)
	if start.Endpoint != "remote" {
		t.Fatalf("start sent to %q, want remote", start.Endpoint)
	}
	h.running(start)
	h.click("Close")
	h.take()
	h.open(shell.Route{Panel: "login", Context: "openai", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	h.want("API key")
	h.take()
	h.answer(start, rpc.AuthStatus{TransactionID: "remote-pending", State: "waiting"})
	cancel := h.call(rpc.MethodAuthCancel)
	if id := params[rpc.AuthTransactionParams](t, cancel).TransactionID; cancel.Endpoint != "remote" || id != "remote-pending" {
		t.Fatalf("cancelled %q on %q, want remote-pending on remote", id, cancel.Endpoint)
	}
	h.want("API key")
	selected := make(map[string]bool)
	for _, node := range h.nodes {
		if node.Desc.Selected {
			selected[node.Desc.Label] = true
		}
	}
	if !selected["local Connected"] || !selected["OpenAI Not signed in"] || selected["ChatGPT Signed in"] {
		t.Fatalf("late reply changed local endpoint or provider: %v", selected)
	}
}
