//go:build gui

package panel

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func TestDecisionSignInNamesVendorAndDescribesKey(t *testing.T) {
	const shared = "This sign-in enables chat and the decision model."
	const format = "The API key starts with nace_sk_."
	h := newHarness(t)
	h.ax = accesstest.New()
	list := providers()
	list.Targets[0].KeyHint = shared
	list.Targets = append(list.Targets, rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "nace"}, DisplayName: "Nace", KeyHint: format, Flows: []string{rpc.AuthFlowAPIKey}})
	h.open(shell.Route{Panel: "login", Context: "openai"})
	h.answer(h.call(rpc.MethodAuthProviders), list)
	h.want("OpenAI", shared)
	h.choose("Nace Not signed in")
	h.want("Nace", format)
	h.reject(shared)
	if field := h.ax.Find(t, "API key", platform.RoleSecureField); field.Description != format {
		t.Errorf("secure field description = %q, want %q", field.Description, format)
	}
}
