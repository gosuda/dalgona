//go:build gui

package panel

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

var (
	openaiTarget = rpc.AuthTarget{Kind: "provider", ID: "openai"}
	chatTarget   = rpc.AuthTarget{Kind: "provider", ID: "chatgpt"}
)

func providers() rpc.AuthProvidersResponse {
	return rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{
		{Target: openaiTarget, DisplayName: "OpenAI", Flows: []string{rpc.AuthFlowAPIKey}},
		{Target: chatTarget, DisplayName: "ChatGPT", SignedIn: true, AccountLabel: "me@example.com", Flows: []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode, rpc.AuthFlowDeviceCode}},
	}}
}

func loginOn(t *testing.T, ep state.EndpointView) *harness {
	t.Helper()
	h := newHarness(t, ep)
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: ep.ID}})
	h.answer(h.call("dalgona/auth/providers"), providers())
	h.take()
	return h
}

func TestDeciderLoginKeyHintIsAccessibleBeforeEntryAndClearsOnProviderSwitch(t *testing.T) {
	const hint = "Account ID, a colon, then the API token"
	h := newHarness(t)
	h.ax = accesstest.New()
	list := providers()
	list.Targets = append(list.Targets, rpc.AuthDescriptor{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cloudflare-workers-ai"},
		DisplayName: "Workers AI",
		Flows:       []string{rpc.AuthFlowAPIKey},
		KeyHint:     hint,
	})
	h.open(shell.Route{Panel: "login", Context: "cloudflare-workers-ai"})
	h.answer(h.call(rpc.MethodAuthProviders), list)
	h.want(hint)
	if got := h.ax.Find(t, "API key", platform.RoleSecureField); got.Description != hint {
		t.Fatalf("the secure field did not explain the credential format: %q", got.Description)
	}
	h.choose("OpenAI Not signed in")
	h.reject(hint)
	if got := h.ax.Find(t, "API key", platform.RoleSecureField); got.Description != "" {
		t.Fatalf("provider without a hint retained %q", got.Description)
	}
}

func TestDeciderLoginPreselectsOnlyTheRequestedProviderAndAllowsSwitching(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "login", Context: "openai"})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	if got := h.selected(); got != "OpenAI Not signed in" {
		t.Fatalf("login opened on %q instead of OpenAI", got)
	}
	h.choose("ChatGPT Signed in")
	if got := h.selected(); got != "ChatGPT Signed in" {
		t.Fatalf("provider switch left %q selected", got)
	}
	h.open(shell.Route{Panel: "login"})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	if got := h.selected(); got != "" {
		t.Fatalf("plain login retained %q", got)
	}
}

func TestDeciderLoginUnknownProviderDoesNotHideOrSelectOtherTargets(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "login", Context: "missing"})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	h.want("OpenAI Not signed in", "ChatGPT Signed in")
	if got := h.selected(); got != "" {
		t.Fatalf("unknown provider selected %q", got)
	}
}

func TestAPIKeyFlowStartsWithoutCallbackAndSubmitsTheExactKey(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("OpenAI Not signed in")
	h.typeInto(&h.panels.login.key, "  sk-test\u00a0 ")
	h.click("Log in")
	start := h.call("dalgona/auth/start")
	raw := rawParams(t, start)
	if _, has := raw["callbackMode"]; has || raw["flow"] != rpc.AuthFlowAPIKey || !start.Operation {
		t.Fatalf("API-key start params %v", raw)
	}
	h.answer(start, rpc.AuthStatus{TransactionID: "tx-1", Target: openaiTarget, State: rpc.AuthStateAwaitingInput})
	submit := params[rpc.AuthSubmitParams](t, h.call("dalgona/auth/submit"))
	if submit.TransactionID != "tx-1" || submit.Response != (rpc.AuthResponse{Kind: rpc.AuthFlowAPIKey, Value: "  sk-test\u00a0 "}) {
		t.Fatalf("submitted %+v, want the key unchanged", submit)
	}
}

func TestDeciderLoginSuccessGuidesSelection(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "login", Context: "openai"})
	h.answer(h.call(rpc.MethodAuthProviders), providers())
	h.typeInto(&h.panels.login.key, "sk-test")
	h.click("Log in")
	h.answer(h.call(rpc.MethodAuthStart), rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateAwaitingInput})
	h.answer(h.call(rpc.MethodAuthSubmit), rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateSucceeded})
	h.want("Presets", "Decider", "choose OpenAI")
}

func TestAPIKeyFailureStaysBesideTheFieldAndSuccessClearsTheSecret(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("OpenAI Not signed in")
	h.typeInto(&h.panels.login.key, "sk-bad")
	h.click("Log in")
	h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateAwaitingInput})
	h.fail(h.call("dalgona/auth/submit"), "the key was rejected")
	h.want("the key was rejected")
	if h.closed != 0 || h.panels.login.key.text() != "sk-bad" {
		t.Fatalf("API-key failure closed the panel or lost the field %q", h.panels.login.key.text())
	}
	h.click("Log in")
	h.answer(h.call("dalgona/auth/submit"), rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateSucceeded})
	h.want("Logged in to OpenAI.")
	if h.panels.login.key.text() != "" {
		t.Fatal("the secret field kept the key after the flow ended")
	}
	if refresh := submitted[state.RefreshEndpoint](h.intents); len(refresh) != 1 {
		t.Fatal("success did not refresh account state and models")
	}
}

func TestEmptyAPIKeyIsRefusedLocally(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("OpenAI Not signed in")
	h.typeInto(&h.panels.login.key, " \t")
	h.click("Log in")
	h.want("Enter the API key.")
	if len(submitted[state.Call](h.intents)) != 0 {
		t.Fatal("a blank key started a login")
	}
}

func TestRemoteEndpointOffersOnlyCallbackFreeFlows(t *testing.T) {
	remote := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
	remote.choose("ChatGPT Signed in")
	remote.reject(flowLabels[rpc.AuthFlowBrowserCallback])
	remote.want(flowLabels[rpc.AuthFlowManualCode], flowLabels[rpc.AuthFlowDeviceCode])
	home := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	home.choose("ChatGPT Signed in")
	home.want(flowLabels[rpc.AuthFlowBrowserCallback])
	home.click("Continue")
	if p := rawParams(t, home.call("dalgona/auth/start")); p["callbackMode"] != "backendLoopback" {
		t.Fatalf("browser flow callback %v", p["callbackMode"])
	}
}

func TestDeviceFlowShowsCodeAndDropsStatusFromAnotherGeneration(t *testing.T) {
	h := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.choose(flowLabels[rpc.AuthFlowDeviceCode])
	h.click("Continue")
	start := h.call("dalgona/auth/start")
	if p := rawParams(t, start); p["flow"] != rpc.AuthFlowDeviceCode || p["callbackMode"] != "device" {
		t.Fatalf("device start %v", p)
	}
	h.answer(start, rpc.AuthStatus{TransactionID: "tx-2", State: "waiting", Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowDeviceCode, VerificationURL: "https://example.com/device", UserCode: "WXYZ-1234", ExpiresAt: "2027-01-15T08:00:00.000Z"}})
	h.want("https://example.com/device", "Enter this code: WXYZ-1234", "Copy link", "Copy code", "Expires at", "Waiting for the sign-in to finish")
	h.wait(pollEvery)
	poll := h.call("dalgona/auth/status")
	h.calls[poll.ID] = state.CallView{ID: poll.ID, Endpoint: box, Generation: 2, State: state.CallSucceeded, Result: []byte(`{"transactionId":"tx-2","state":"succeeded"}`)}
	h.settle()
	h.want("The connection to the endpoint changed")
	h.reject("Logged in to ChatGPT.")
}

func TestClosingTheLoginPanelCancelsItsFlow(t *testing.T) {
	h := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.choose(flowLabels[rpc.AuthFlowManualCode])
	h.click("Continue")
	h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-3", State: "waiting", Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowManualCode, AuthorizationURL: "https://auth.example.com/a", Prompt: "Paste the redirect URL or the authorization code"}})
	h.want("Paste the redirect URL or the authorization code", "Closing this panel cancels the sign-in.")
	h.take()
	h.click("Close")
	cancel := h.call("dalgona/auth/cancel")
	if p := params[rpc.AuthTransactionParams](t, cancel); p.TransactionID != "tx-3" || cancel.Endpoint != box {
		t.Fatalf("close cancelled %v on %s", p, cancel.Endpoint)
	}
}

func TestLateStartResponseIsCancelledAfterClose(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.click("Continue")
	start := h.call("dalgona/auth/start")
	h.running(start)
	h.click("Close")
	h.take()
	h.answer(start, rpc.AuthStatus{TransactionID: "tx-late", State: "waiting"})
	cancel := h.call("dalgona/auth/cancel")
	if p := params[rpc.AuthTransactionParams](t, cancel); p.TransactionID != "tx-late" {
		t.Fatalf("late start cancelled %v", p)
	}
}

func TestOAuthFailureOffersAFreshTryAgain(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.click("Continue")
	h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-4", State: rpc.AuthStateFailed, Error: "denied by the provider"})
	h.want("Sign-in failed: denied by the provider")
	h.click("Try again")
	if p := rawParams(t, h.call("dalgona/auth/start")); p["flow"] != rpc.AuthFlowBrowserCallback {
		t.Fatalf("Try again started %v", p)
	}
}

func TestProviderDetailsShowAccountAndLogout(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.want("Signed in as me@example.com.")
	h.click("Log out")
	call := h.call("dalgona/auth/logout")
	if p := params[rpc.AuthTargetParams](t, call); p.Target != chatTarget || !call.Operation {
		t.Fatalf("logout %v", p)
	}
	h.answer(call, map[string]any{"signedIn": false})
	h.want("Logged out of ChatGPT. Models from it are no longer available; your drafts are kept.")
	if refresh := submitted[state.RefreshEndpoint](h.intents); len(refresh) != 1 {
		t.Fatal("logout did not refresh models")
	}
}

type openedLink struct {
	link    string
	schemes []string
}

func TestCursorFlowOmitsTheCallbackModeAndHandsOffToTheApplicationOnce(t *testing.T) {
	const link = "cursor://anysphere.cursor-deeplink/login?challenge=c-7"
	cursorTarget := rpc.AuthTarget{Kind: "provider", ID: "cursor"}
	launches := make(chan openedLink, 4)
	real := openURL
	openURL = func(_ context.Context, target string, schemes ...string) error {
		launches <- openedLink{link: target, schemes: schemes}
		return nil
	}
	t.Cleanup(func() { openURL = real })
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected))
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call("dalgona/auth/providers"), rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{Target: cursorTarget, DisplayName: "Cursor", Flows: []string{"cursorDeepLink"}}}})
	h.take()
	h.choose("Cursor Not signed in")
	h.click("Continue")
	start := h.call("dalgona/auth/start")
	checkCursorStart(t, start, cursorTarget)
	h.answer(start, rpc.AuthStatus{TransactionID: "tx-7", Target: cursorTarget, State: "waiting", Challenge: &rpc.AuthChallenge{Kind: "cursorDeepLink", AuthorizationURL: link, Prompt: "Approve the sign-in in the Cursor application."}})
	h.want("Approve the sign-in in the Cursor application.", link, "Copy link", "Waiting for the sign-in to finish")
	h.reject("Open in browser")
	h.take()
	h.click("Open Cursor")
	if got := awaitLaunch(t, launches); got.link != link || !slices.Equal(got.schemes, []string{"https", "cursor"}) {
		t.Fatalf("Open Cursor launched %q with schemes %v, want the challenge link with https and cursor", got.link, got.schemes)
	}
	for range 200 {
		if h.settle(); !h.panels.login.opening {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(launches) != 0 || h.panels.login.opening {
		t.Fatalf("one click launched the link %d more times (still opening: %v)", len(launches), h.panels.login.opening)
	}
	h.reject("Unable to open the link")
	if got := h.methods(); len(got) != 0 {
		t.Fatalf("the handoff sent %v, want no daemon call", got)
	}
}

func checkCursorStart(t *testing.T, start state.Call, target rpc.AuthTarget) {
	t.Helper()
	raw := rawParams(t, start)
	if _, has := raw["callbackMode"]; has || raw["flow"] != "cursorDeepLink" || !start.Operation || start.Endpoint != local {
		t.Fatalf("Cursor start params %v on %s, want flow cursorDeepLink without callbackMode", raw, start.Endpoint)
	}
	if got := params[rpc.AuthStartParams](t, start).Target; got != target {
		t.Fatalf("Cursor start target %+v, want the listed identifier", got)
	}
}

func awaitLaunch(t *testing.T, launches <-chan openedLink) openedLink {
	t.Helper()
	select {
	case got := <-launches:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("Open Cursor never reached the link opener")
		return openedLink{}
	}
}

func manualFlow(t *testing.T) *harness {
	t.Helper()
	h := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
	h.choose("ChatGPT Signed in")
	h.choose(flowLabels[rpc.AuthFlowManualCode])
	h.click("Continue")
	h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-3", State: "waiting", Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowManualCode, AuthorizationURL: "https://auth.example.com/a"}})
	h.take()
	return h
}

func TestManualFlowSubmitsThePastedTextWithItsWireKind(t *testing.T) {
	cases := map[string]string{
		" https://app.example.com/cb?code=4/0Ab&state=s1 ": "redirectUrl",
		" 4/0Ab-Cd_ef#  ": "authorizationCode",
	}
	for value, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			h := manualFlow(t)
			h.typeInto(&h.panels.login.paste, value)
			h.click("Submit code")
			call := h.call("dalgona/auth/submit")
			got := params[rpc.AuthSubmitParams](t, call)
			if got.TransactionID != "tx-3" || got.Response != (rpc.AuthResponse{Kind: kind, Value: value}) || call.Endpoint != box || !call.Operation {
				t.Fatalf("submitted %+v on %s (operation %v), want kind %s with the text unchanged", got, call.Endpoint, call.Operation, kind)
			}
		})
	}
}

func TestManualFlowRefusesBlankAndOversizedPastes(t *testing.T) {
	h := manualFlow(t)
	h.typeInto(&h.panels.login.paste, " \t")
	h.click("Submit code")
	h.want("Paste the redirect URL or the authorization code.")
	h.panels.login.paste.clear()
	h.typeInto(&h.panels.login.paste, strings.Repeat("a", pastedLimit+1))
	h.want("This text is over the 16384 byte limit. Shorten it to continue.")
	h.click("Submit code")
	if got := h.methods(); len(got) != 0 {
		t.Fatalf("a blank or oversized paste sent %v", got)
	}
}

func TestManualFlowRejectionKeepsThePastedText(t *testing.T) {
	h := manualFlow(t)
	h.typeInto(&h.panels.login.paste, "4/0Ab-wrong")
	h.click("Submit code")
	first := h.call("dalgona/auth/submit")
	h.calls[first.ID] = state.CallView{ID: first.ID, Endpoint: box, Generation: 1, State: state.CallFailed, Err: rpc.NativeKind(rpc.ErrorInvalidParams)}
	h.settle()
	if h.closed != 0 || h.panels.login.paste.text() != "4/0Ab-wrong" {
		t.Fatalf("an invalid_params reply closed the panel or lost the field %q", h.panels.login.paste.text())
	}
	h.take()
	h.click("Submit code")
	if got := params[rpc.AuthSubmitParams](t, h.call("dalgona/auth/submit")); got.Response != (rpc.AuthResponse{Kind: "authorizationCode", Value: "4/0Ab-wrong"}) {
		t.Fatalf("the retry submitted %+v", got)
	}
}

func count(methods []string, method string) int {
	n := 0
	for _, m := range methods {
		if m == method {
			n++
		}
	}
	return n
}

func loseCall(t *testing.T, stage string) *harness {
	t.Helper()
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("OpenAI Not signed in")
	h.typeInto(&h.panels.login.key, "sk-test")
	h.click("Log in")
	if stage == "dalgona/auth/submit" {
		h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-1", Target: openaiTarget, State: rpc.AuthStateAwaitingInput})
	}
	lost := h.call(stage)
	h.take()
	h.calls[lost.ID] = state.CallView{ID: lost.ID, Endpoint: local, Generation: 1, State: state.CallUnknown, Err: errors.New("the connection ended")}
	h.settle()
	return h
}

func TestUncertainCompletionRefreshesProvidersBeforeAnotherSubmission(t *testing.T) {
	for _, stage := range []string{"dalgona/auth/start", "dalgona/auth/submit"} {
		t.Run(stage, func(t *testing.T) {
			h := loseCall(t, stage)
			if n := count(h.methods(), "dalgona/auth/providers"); n != 1 {
				t.Fatalf("an uncertain %s reloaded the providers %d times, want 1", stage, n)
			}
			h.want("Checking whether the sign-in finished before offering another attempt.")
			if n, ok := h.button("Logging in"); !ok || !n.Desc.Disabled {
				t.Fatal("Log in is offered before the provider descriptor is refreshed")
			}
			h.click("Logging in")
			h.answer(h.call("dalgona/auth/providers"), providers())
			h.click("Logging in")
			got := h.methods()
			if count(got, "dalgona/auth/providers") != 1 || count(got, "dalgona/auth/start")+count(got, "dalgona/auth/submit") != 0 {
				t.Fatalf("an unsettled %s sent %v, want one provider reload and no credential", stage, got)
			}
		})
	}
}

func groupedProviders() rpc.AuthProvidersResponse {
	return rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{
		{
			Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
			DisplayName: "Anthropic",
			Flows:       []string{rpc.AuthFlowAPIKey, rpc.AuthFlowBrowserCallback},
			Group:       rpc.AuthGroupProviders,
			Order:       2,
			Aliases:     []string{"claude"},
		},
		{
			Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
			DisplayName:  "ChatGPT",
			SignedIn:     true,
			AccountLabel: "ada@example.com",
			Flows:        []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowDeviceCode},
			Group:        rpc.AuthGroupSignedIn,
			Order:        1,
			Aliases:      []string{"codex"},
			Slots: []rpc.AuthSlotSummary{
				{ID: "slot-1", Index: 0, Label: "ada@example.com", Kind: "oauth", Source: "stored", Status: "available", Active: true},
				{ID: "slot-2", Index: 1, Label: "team@example.com", Kind: "oauth", Source: "stored", Status: "cooldown"},
			},
		},
		{
			Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cloudflare"},
			DisplayName: "Cloudflare",
			Flows:       []string{rpc.AuthFlowAPIKey},
			Group:       rpc.AuthGroupRunners,
			Order:       10,
		},
	}}
}

func TestLoginFilterRanksPrefixBeforeEarlierScatteredAlias(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected))
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	list := groupedProviders()
	list.Targets[0].Aliases = []string{"a_b_c"}
	list.Targets = append(list.Targets, rpc.AuthDescriptor{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "abc-late"},
		DisplayName: "ABC Labs",
		Group:       rpc.AuthGroupProviders,
		Order:       99,
		Flows:       []string{rpc.AuthFlowAPIKey},
	})
	h.answer(h.call(rpc.MethodAuthProviders), list)
	h.typeInto(&h.panels.login.filter, "abc")
	h.want("ABC Labs", "Anthropic")
	h.reject("Cloudflare", "ChatGPT")
	rows := flattenAuthGroups(h.panels.login.groupedTargets())
	if len(rows) != 2 || rows[0].Target.ID != "abc-late" || rows[1].Target.ID != "anthropic" {
		t.Fatalf("provider order displaced prefix or omitted scattered alias: %+v", rows)
	}
}

func TestLoginPanelGroupsFiltersBinaryToggleAndSlots(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected))
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call(rpc.MethodAuthProviders), groupedProviders())
	h.want("Signed in", "Providers", "Runners", "ChatGPT", "Anthropic", "Cloudflare", "2 slots")

	h.typeInto(&h.panels.login.filter, "claude")
	h.want("Anthropic")
	h.reject("Cloudflare")

	h.choose("Anthropic Not signed in")
	h.want("Sign in", "API key")
	h.click("Sign in")
	h.click("Continue")
	if got := params[rpc.AuthStartParams](t, h.call(rpc.MethodAuthStart)); got.Flow != rpc.AuthFlowBrowserCallback {
		t.Fatalf("Sign in started %+v, want browserCallback", got)
	}

	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call(rpc.MethodAuthProviders), groupedProviders())
	h.choose("ChatGPT Signed in")
	h.want("Slots (2)", "#1 · ada@example.com · oauth · stored · available · Active", "#2 · team@example.com · oauth · stored · cooldown", "Add slot")
	h.click("Add slot")
	h.want("Adding another credential slot for ChatGPT.")
	h.take()
	h.click("Remove")
	logoutCall := h.call(rpc.MethodAuthLogout)
	if got := params[rpc.AuthTargetParams](t, logoutCall); got.Target.ID != "chatgpt" || got.Target.Name != "slot-1" {
		t.Fatalf("slot Remove sent %+v, want Target.ID=chatgpt Target.Name=slot-1", got)
	}
}

func TestLoginPanelSlotRemoveTargetsSingleSlotAndLogOutWipesAll(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected))
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call(rpc.MethodAuthProviders), groupedProviders())
	h.choose("ChatGPT Signed in")
	h.take()

	h.click("Remove")
	removeCall := h.call(rpc.MethodAuthLogout)
	if got := params[rpc.AuthTargetParams](t, removeCall); got.Target.ID != "chatgpt" || got.Target.Name != "slot-1" {
		t.Fatalf("slot Remove sent %+v, want Target.ID=chatgpt Target.Name=slot-1", got)
	}
	h.answer(removeCall, map[string]any{"signedIn": true})
	remaining := groupedProviders()
	remaining.Targets[1].Slots = remaining.Targets[1].Slots[1:]
	h.answer(h.call(rpc.MethodAuthProviders), remaining)
	h.take()

	h.click("Log out")
	wipeCall := h.call(rpc.MethodAuthLogout)
	if got := params[rpc.AuthTargetParams](t, wipeCall); got.Target.ID != "chatgpt" || got.Target.Name != "" {
		t.Fatalf("Log out sent %+v, want Target.ID=chatgpt empty Target.Name", got)
	}
}

func TestLoginPanelNarrowLayoutStacksWithoutIdleWakeups(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected))
	h.size = image.Pt(420, 1600)
	h.open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: local}})
	h.answer(h.call(rpc.MethodAuthProviders), groupedProviders())
	h.choose("Anthropic Not signed in")
	h.want("Signed in", "Providers", "Runners", "API key")
	assertZeroIdleWakeups(t, h, 3)
}

func TestDescriptorGroupMapsUnsetMCPAndReporterToRunners(t *testing.T) {
	cases := []struct {
		name string
		desc rpc.AuthDescriptor
		want string
	}{
		{
			name: "unset mcp",
			desc: rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "linear"}},
			want: rpc.AuthGroupRunners,
		},
		{
			name: "unset reporter",
			desc: rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: rpc.AuthKindReporter, ID: "sentry"}},
			want: rpc.AuthGroupRunners,
		},
		{
			name: "unset provider",
			desc: rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}},
			want: rpc.AuthGroupProviders,
		},
		{
			name: "signed in mcp",
			desc: rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "linear"}, SignedIn: true},
			want: rpc.AuthGroupSignedIn,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := descriptorGroup(tc.desc); got != tc.want {
				t.Fatalf("descriptorGroup(%+v) = %q, want %q", tc.desc, got, tc.want)
			}
		})
	}
}
