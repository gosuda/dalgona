package rpc

import (
	json "encoding/json/v2"
	"reflect"
	"strings"
	"testing"
)

func TestAuthDescriptorExtendedRoundtripAndSchema(t *testing.T) {
	t.Parallel()
	resp := AuthProvidersResponse{
		Targets: []AuthDescriptor{
			{
				Target:       AuthTarget{Kind: AuthKindProvider, ID: "chatgpt"},
				DisplayName:  "ChatGPT",
				SignedIn:     true,
				AccountLabel: "ada@example.com",
				Flows:        []string{AuthFlowBrowserCallback, AuthFlowDeviceCode},
				Group:        AuthGroupSignedIn,
				Order:        1,
				Aliases:      []string{"codex", "openai-codex"},
				Slots: []AuthSlotSummary{
					{
						ID:     "chatgpt:oauth:acct-1",
						Index:  0,
						Label:  "ada@example.com",
						Kind:   "oauth",
						Source: "stored",
						Status: "available",
						Active: true,
					},
					{
						ID:     "chatgpt:oauth:acct-2",
						Index:  1,
						Label:  "team@example.com",
						Kind:   "oauth",
						Source: "stored",
						Status: "cooldown",
					},
				},
			},
			{
				Target:      AuthTarget{Kind: AuthKindProvider, ID: "openai"},
				DisplayName: "OpenAI",
				SignedIn:    false,
				Flows:       []string{AuthFlowAPIKey},
				Group:       AuthGroupProviders,
				Order:       2,
			},
			{
				Target:      AuthTarget{Kind: AuthKindProvider, ID: "cloudflare"},
				DisplayName: "Cloudflare",
				SignedIn:    false,
				Flows:       []string{AuthFlowAPIKey},
				Group:       AuthGroupRunners,
				Order:       100,
			},
		},
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("Marshal AuthProvidersResponse: %v", err)
	}
	if err := validateDalgona(t, "dalgona.auth.providers.result.json", raw); err != nil {
		t.Fatalf("schema rejected AuthProvidersResponse %s: %v", raw, err)
	}
	var got AuthProvidersResponse
	if err := json.Unmarshal(raw, &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("Unmarshal AuthProvidersResponse: %v", err)
	}
	if !reflect.DeepEqual(got, resp) {
		t.Fatalf("AuthProvidersResponse roundtrip mismatch:\ngot  %+v\nwant %+v", got, resp)
	}
}

func TestAuthDescriptorOmitZeroBackwardCompatibility(t *testing.T) {
	t.Parallel()
	minimal := AuthProvidersResponse{
		Targets: []AuthDescriptor{{
			Target:      AuthTarget{Kind: AuthKindProvider, ID: "openai"},
			DisplayName: "OpenAI",
			SignedIn:    false,
			Flows:       []string{AuthFlowAPIKey},
		}},
	}
	raw, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("Marshal minimal AuthProvidersResponse: %v", err)
	}
	text := string(raw)
	for _, omitted := range []string{`"group"`, `"order"`, `"aliases"`, `"slots"`} {
		if strings.Contains(text, omitted) {
			t.Fatalf("minimal AuthDescriptor unexpectedly encoded %s: %s", omitted, text)
		}
	}
	if err := validateDalgona(t, "dalgona.auth.providers.result.json", raw); err != nil {
		t.Fatalf("schema rejected minimal AuthProvidersResponse: %v", err)
	}
}
