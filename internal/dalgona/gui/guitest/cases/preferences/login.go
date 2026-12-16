//go:build gui

package preferences

import (
	"errors"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func loginCases() []cases.Case {
	list := guitest.Scene{Panel: "login", Label: "Filter providers"}
	return []cases.Case{
		{Component: 26, Route: "login", State: "providers", Step: "open", Scene: list, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Log in")
			if reveal(t, r, "Anthropic Signed in", platform.RoleRadioButton).Checked || has(r, "Log out", platform.RoleButton) {
				t.Fatal("opening the provider list selected an account")
			}
		}},
		{Component: 26, Route: "login", State: "filtered", Step: "alias", Scene: list, Exercise: filterProvider("codex")},
		{Component: 26, Route: "login", State: "filtered-empty", Step: "query", Scene: list, Exercise: filterProvider("nonexistent")},
		{Component: 26, Route: "login", State: "selected", Step: "show-key-field", Scene: list, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Log in")
			choose(t, r, "OpenAI Signed in")
			field := reveal(t, r, "API key", platform.RoleSecureField)
			if field.Value != "" {
				t.Fatal("provider selection prefilled a credential")
			}
			reveal(t, r, "Log out", platform.RoleButton)
		}},
		{Component: 26, Route: "login", State: "disabled", Step: "start-sign-in", Scene: guitest.Scene{Panel: "login", Label: "Filter providers", Setup: hybrid}, Exercise: lockedMethods},
		{Component: 26, Route: "login", State: "unavailable", Step: "select-provider", Scene: guitest.Scene{Panel: "login", Label: "Filter providers", Setup: reply(rpc.MethodAuthProviders, rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
			Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "review"}, DisplayName: "Review", UnavailableReason: "Disabled on this endpoint",
		}}}, nil)}, Exercise: unavailableProvider},
		{Component: 26, Route: "login", State: "empty", Step: "open", Scene: guitest.Scene{Panel: "login", Label: "no sign-in providers", Setup: reply(rpc.MethodAuthProviders, rpc.AuthProvidersResponse{}, nil)}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Log in")
			if has(r, "Filter providers", platform.RoleTextField) || has(r, "Continue", platform.RoleButton) {
				t.Fatal("empty provider list offered authentication")
			}
		}},
		{Component: 26, Route: "login", State: "failed", Step: "offer-retry", Scene: guitest.Scene{Panel: "login", Label: "Unable to list providers", Setup: reply(rpc.MethodAuthProviders, nil, errors.New("provider catalog unavailable"))}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Log in")
			reveal(t, r, "Try again", platform.RoleButton)
		}},
	}
}

func filterProvider(query string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		dialog(t, r, "Log in")
		field := r.Access.Find(t, "Filter providers", platform.RoleTextField)
		r.Access.Request(t, field, platform.ActionFocus)
		require(t, r.Advance(0))
		require(t, r.Input(key.EditEvent{Text: query}))
		require(t, r.Until("provider filter updated", func() bool {
			n, ok := r.Access.Tree.Snapshot().Node(field.ID)
			return ok && n.Value == query && !has(r, "Anthropic Signed in", platform.RoleRadioButton)
		}))
		if query == "codex" {
			reveal(t, r, "OpenAI Signed in", platform.RoleRadioButton)
		} else {
			require(t, r.Wait("No providers or runners match this filter"))
		}
	}
}

func hybrid(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodAuthStart] = pending
	return reply(rpc.MethodAuthProviders, rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
		Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "review"}, DisplayName: "Review", Flows: []string{rpc.AuthFlowDeviceCode, rpc.AuthFlowAPIKey},
	}}}, nil)(f)
}

func lockedMethods(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Log in")
	choose(t, r, "Review Not signed in")
	start := reveal(t, r, "Continue", platform.RoleButton)
	r.Access.Request(t, start, platform.ActionActivate)
	require(t, r.Wait("Stop sign-in"))
	wheel(t, r, -90)
	for _, method := range []string{"Sign in", "API key"} {
		if !r.Access.Find(t, method, platform.RoleButton).Disabled {
			t.Fatalf("%q allowed switching methods during sign-in", method)
		}
	}
}

func unavailableProvider(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Log in")
	choose(t, r, "Review Not signed in")
	scrollToText(t, r, "Sign-in is unavailable:")
	if has(r, "Continue", platform.RoleButton) || has(r, "API key", platform.RoleSecureField) {
		t.Fatal("unavailable provider offered sign-in")
	}
}
