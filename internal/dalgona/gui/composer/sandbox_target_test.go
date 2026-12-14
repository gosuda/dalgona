//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestSandboxCommandRefusesAmbiguousDraftEndpoint(t *testing.T) {
	h := quickSelectorHarness(t)
	h.env.Thread = state.ThreadKey{}
	h.view.endpoints = append(h.view.endpoints, state.EndpointView{ID: "box", Phase: client.PhaseConnected, Live: true})
	h.frame()
	const typed = "/sandbox read-only"
	h.typeText(typed)
	h.press(key.NameReturn, 0)
	if got := intentsOf[state.SetThreadSandbox](h); len(got) != 0 {
		t.Fatalf("ambiguous sandbox selection submitted %+v", got)
	}
	if h.text() != typed || !h.showsPrefix("Open a thread on the intended endpoint") {
		t.Fatalf("draft %q, notice %q", h.text(), h.dock.notice.text)
	}
}
