package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const cloudflareKeyHint = "Account ID, a colon, then the API token"

func openKeyEntry(t *testing.T, provider rpc.AuthDescriptor) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.executeSlash("login", provider.Target.ID)
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{provider}}})
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.login == nil || m.login.phase != loginAPIKey {
		t.Fatalf("Enter on %s did not open the API key field: %#v", provider.Target.ID, m.login)
	}
	return m
}

func keyProvider(id, hint string) rpc.AuthDescriptor {
	return rpc.AuthDescriptor{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: id},
		DisplayName: id,
		Group:       rpc.AuthGroupProviders,
		Order:       1,
		Flows:       []string{rpc.AuthFlowAPIKey},
		KeyHint:     hint,
	}
}

func TestLoginKeyEntryShowsProviderKeyHintInReservedRow(t *testing.T) {
	t.Parallel()
	hinted := openKeyEntry(t, keyProvider("cloudflare-workers-ai", cloudflareKeyHint))
	plain := openKeyEntry(t, keyProvider("openai", ""))

	assertContains(t, dockText(hinted), "API key", "cloudflare-workers-ai", cloudflareKeyHint)
	plainView := dockText(plain)
	assertContains(t, plainView, "API key", "openai", "Type the key. It is saved only when this provider accepts it.")
	if strings.Contains(plainView, cloudflareKeyHint) {
		t.Fatalf("a provider without a key hint shows one:\n%s", plainView)
	}
	if got, want := len(hinted.dockLines()), len(plain.dockLines()); got != want {
		t.Fatalf("the key hint changed the dock height from %d to %d rows", want, got)
	}
}
