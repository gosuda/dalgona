package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type loginNoticeCase struct {
	name     string
	params   string
	provider string
	detail   string
	failed   bool
}

func TestLoginCompletedNotice(t *testing.T) {
	t.Parallel()
	for _, tc := range []loginNoticeCase{
		{
			name:     "success",
			params:   `{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`,
			provider: "openai",
			detail:   "Signed in to openai. Run /model to choose a model",
		},
		{
			name:   "failure",
			params: `{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"failed","success":false,"error":"openai did not accept the API key; it was not saved"}`,
			detail: "Login failed: openai did not accept the API key; it was not saved. Run /login again.",
			failed: true,
		},
		{
			name:   "failure without error text",
			params: `{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"failed","success":false}`,
			detail: "Login failed: unknown error. Run /login again.",
			failed: true,
		},
		{
			name:   "failure without provider",
			params: `{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"state":"failed","success":false,"error":"bad token"}`,
			detail: "Login failed: bad token. Run /login again.",
			failed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLoginCompletedNotice(t, tc)
		})
	}
}

func assertLoginCompletedNotice(t *testing.T, tc loginNoticeCase) {
	t.Helper()
	m := newModel(nil, Options{}, nil)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 200, Height: 24})
	m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(tc.params)))
	if m.notice != tc.detail {
		t.Fatalf("notice = %q, want %q", m.notice, tc.detail)
	}
	if !tc.failed && !strings.Contains(m.notice, tc.provider) {
		t.Fatalf("notice %q does not name the provider %q", m.notice, tc.provider)
	}
	if m.noticeError != tc.failed {
		t.Fatalf("noticeError = %v, want %v", m.noticeError, tc.failed)
	}
	live := stripANSI(m.liveRow())
	if tc.failed {
		requireFailedLoginLiveRow(t, live)
	} else {
		requireSuccessLoginLiveRow(t, live)
	}
}

func requireFailedLoginLiveRow(t *testing.T, live string) {
	t.Helper()
	requireLoginLiveRowNamesCommand(t, live)
	if strings.Contains(live, "Signed in") {
		t.Fatalf("failure live row claims a sign-in: %q", live)
	}
}

func requireSuccessLoginLiveRow(t *testing.T, live string) {
	t.Helper()
	requireLoginLiveRowNamesCommand(t, live)
	if strings.Contains(strings.ToLower(live), "failed") {
		t.Fatalf("success live row claims a failure: %q", live)
	}
}

func requireLoginLiveRowNamesCommand(t *testing.T, live string) {
	t.Helper()
	if !strings.Contains(live, "/model") && !strings.Contains(live, "/login") {
		t.Fatalf("live row %q names neither /model nor /login", live)
	}
}

func TestLoginNoticeWaitsForProvider(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.applyLogin(&rpc.AuthStatus{
		TransactionID: "tx-1",
		State:         rpc.AuthStateWaiting,
		Challenge:     &rpc.AuthChallenge{Kind: rpc.AuthFlowDeviceCode, VerificationURL: "https://example.test/auth", UserCode: "ABCD-1234"},
	})
	want := "Open https://example.test/auth to sign in; enter code ABCD-1234; waiting for the provider to confirm"
	if m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestLoginResponseWithoutURLShowsNothing(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.applyLogin(&rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateAwaitingInput, Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowAPIKey}})
	if m.notice != "" {
		t.Fatalf("notice = %q, want no notice; the outcome arrives as dalgona/auth/completed", m.notice)
	}
}

func providerList() *rpc.AuthProvidersResponse {
	return &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"}, DisplayName: "Anthropic", Flows: []string{rpc.AuthFlowAPIKey}},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"}, DisplayName: "ChatGPT", Flows: []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode, rpc.AuthFlowDeviceCode}},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}, DisplayName: "OpenAI", SignedIn: true, Flows: []string{rpc.AuthFlowAPIKey}},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"}, DisplayName: "Cursor", Flows: []string{}},
	}}
}

func openLoginPanel(t *testing.T, client caller, argument string) model {
	t.Helper()
	m := newTestModel(client, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.executeSlash("login", argument)
	m, _ = drive(t, m, resultMsg{op: "providers", value: providerList()})
	if m.login == nil {
		t.Fatal("login panel did not open")
	}
	return m
}

func TestNarrowLoginEscapeClearsFilterBeforeClosing(t *testing.T) {
	t.Parallel()
	for _, loading := range []bool{true, false} {
		m := newTestModel(new(fakeCaller), Options{})
		m.screen.width, m.screen.height = 40, 12
		m.openLogin("")
		if !loading {
			m.applyProviders(resultMsg{op: "providers", value: providerList()})
		}
		m, _ = drive(t, m, press('z', 0, "z"))
		assertContains(t, strings.Join(m.loginPanelView().actions, " "), "Esc clear filter")
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if m.login == nil || m.login.filter != "" {
			t.Fatalf("loading=%v: first Esc closed the filtered list or left its filter", loading)
		}
		assertContains(t, strings.Join(m.loginPanelView().actions, " "), "Esc close")
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if m.login != nil {
			t.Fatalf("loading=%v: Esc did not close the unfiltered list", loading)
		}
	}
}

func TestFilteredProviderHintMatchesEscape(t *testing.T) {
	t.Parallel()
	for _, size := range []tea.WindowSizeMsg{{Width: 61, Height: 6}, {Width: 80, Height: 6}, {Width: 120, Height: 12}} {
		m := openLoginPanel(t, new(fakeCaller), "")
		m, _ = drive(t, m, size)
		m, _ = drive(t, m, press('o', 0, "o"))
		assertContains(t, dockText(m), "Esc clear filter")
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if m.login == nil || m.login.filter != "" {
			t.Fatalf("%dx%d: Esc did not clear the provider filter", size.Width, size.Height)
		}
		assertContains(t, dockText(m), "Esc close")
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if m.login != nil {
			t.Fatalf("%dx%d: Esc did not close the provider list", size.Width, size.Height)
		}
	}
}

func assertOperationID(t *testing.T, id string) {
	t.Helper()
	if _, err := rpc.OperationTime(id); err != nil {
		t.Fatalf("operationId %q is not a valid UUIDv7: %v", id, err)
	}
}

func TestLoginPanelApiKeyFlow(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "sk-live-test")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, command)
	assertAPIKeyStartSubmitCalls(t, caller.calls, "openai", "sk-live-test")
	if m.login != nil {
		t.Fatal("login panel stayed open after the provider accepted the key")
	}
	m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`)))
	assertShown(t, m, "Signed in to openai. Run /model to choose a model")
}

func assertAPIKeyStartSubmitCalls(t *testing.T, calls []callRecord, provider, key string) {
	t.Helper()
	if len(calls) < 2 {
		t.Fatalf("calls = %#v, want dalgona/auth/start and dalgona/auth/submit", calls)
	}
	assertAPIKeyStartCall(t, calls[len(calls)-2], provider)
	assertAPIKeySubmitCall(t, calls[len(calls)-1], key)
}

func assertAPIKeyStartCall(t *testing.T, call callRecord, provider string) {
	t.Helper()
	params, ok := call.params.(rpc.AuthStartParams)
	want := rpc.AuthStartParams{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider}, Flow: rpc.AuthFlowAPIKey, OperationID: params.OperationID}
	if call.method != rpc.MethodAuthStart || !ok || params != want {
		t.Fatalf("start call = %s %#v, want dalgona/auth/start %#v", call.method, call.params, want)
	}
	assertOperationID(t, params.OperationID)
}

func assertAPIKeySubmitCall(t *testing.T, call callRecord, key string) {
	t.Helper()
	params, ok := call.params.(rpc.AuthSubmitParams)
	want := rpc.AuthSubmitParams{TransactionID: "tx-1", Response: rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key}, OperationID: params.OperationID}
	if call.method != rpc.MethodAuthSubmit || !ok || params != want {
		t.Fatalf("submit call = %s %#v, want dalgona/auth/submit %#v", call.method, call.params, want)
	}
	assertOperationID(t, params.OperationID)
}

func TestLoginAPIKeyIsSentWithItsExactText(t *testing.T) {
	t.Parallel()
	const key = " sk-live test\t"
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "  ")
	before := len(caller.calls)
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, command)
	if len(caller.calls) != before || m.login == nil {
		t.Fatalf("enter on a blank key made %d requests or closed the panel, want neither", len(caller.calls)-before)
	}
	if m.login.err != "Enter the API key." {
		t.Fatalf("enter on a blank key showed %q, want Enter the API key.", m.login.err)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace}, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m, _ = drive(t, m, tea.PasteMsg{Content: key})
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	runPickCommand(t, m, command)
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.AuthSubmitParams)
	if last.method != rpc.MethodAuthSubmit || !ok || params.Response != (rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key}) {
		t.Fatalf("last call = %#v, want dalgona/auth/submit with the key %q", last, key)
	}
}

func TestLoginPanelDeviceCodeMethod(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "chatgpt")
	view := m.View().Content
	assertContains(t, view, "Browser", "Manual code", "Device code")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runPickCommand(t, m, command)
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.AuthStartParams)
	wantTarget := rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"}
	if last.method != rpc.MethodAuthStart || !ok || params.Target != wantTarget || params.Flow != rpc.AuthFlowDeviceCode || params.CallbackMode != rpc.AuthCallbackDevice {
		t.Fatalf("last call = %s %#v, want dalgona/auth/start deviceCode for chatgpt", last.method, last.params)
	}
	assertOperationID(t, params.OperationID)
}

func TestLoginPanelManualCodeSubmitsPastedRedirectAndCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value string
		kind  string
	}{
		{"redirect url", "http://127.0.0.1:1455/auth/callback?code=abc&state=s1", rpc.AuthResponseRedirectURL},
		{"authorization code", "code-123#s1", rpc.AuthResponseAuthorizationCode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := openLoginPanel(t, caller, "chatgpt")
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			m, _ = drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
				TransactionID: "tx-manual",
				State:         rpc.AuthStateWaiting,
				Challenge:     &rpc.AuthChallenge{Kind: rpc.AuthFlowManualCode, AuthorizationURL: "https://auth.example/start"},
			}})
			assertContains(t, stripANSI(m.View().Content), "Code or URL: ", "https://auth.example/start")
			m, _ = drive(t, m, tea.PasteMsg{Content: tc.value})
			m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
			runPickCommand(t, m, command)
			last := caller.calls[len(caller.calls)-1]
			params, ok := last.params.(rpc.AuthSubmitParams)
			if last.method != rpc.MethodAuthSubmit || !ok || params.TransactionID != "tx-manual" || params.Response != (rpc.AuthResponse{Kind: tc.kind, Value: tc.value}) {
				t.Fatalf("last call = %#v, want dalgona/auth/submit %s %q", last, tc.kind, tc.value)
			}
			assertOperationID(t, params.OperationID)
		})
	}
}

func TestReviewCommandKeepsActiveLoginField(t *testing.T) {
	t.Parallel()
	const link = "https://auth.example.test/start"
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "chatgpt")
	enter := press(tea.KeyEnter, 0, "")
	m = pressKeys(t, m, press(tea.KeyDown, 0, ""), enter)
	status := authChallengeStatus("tx-review", rpc.AuthFlowManualCode, link, "", "")
	m, _ = drive(t, m, resultMsg{op: "login", value: status})

	send := func(key tea.KeyPressMsg) {
		t.Helper()
		next, command := drive(t, m, key)
		m = runPickCommand(t, next, command)
	}
	send(press('4', 0, "4"))
	send(press('2', 0, "2"))
	send(press('o', tea.ModCtrl, ""))
	assertContains(t, stripANSI(m.View().Content), "Review ·", link)
	for _, r := range "/ex" {
		send(press(r, 0, string(r)))
	}
	assertContains(t, stripANSI(m.View().Content), "› /ex")
	send(press(tea.KeyEscape, 0, ""))
	if view := stripANSI(m.View().Content); !strings.Contains(view, "Code or URL: **") {
		t.Fatalf("Esc did not restore the partly typed manual code:\n%s", view)
	}
	send(press('7', 0, "7"))
	if len(caller.calls) != 0 {
		t.Fatalf("requests before Enter = %#v, want none", caller.calls)
	}

	send(enter)
	if len(caller.calls) != 1 {
		t.Fatalf("requests after Enter = %#v, want one manual code submission", caller.calls)
	}
	call := caller.calls[0]
	params, ok := call.params.(rpc.AuthSubmitParams)
	want := rpc.AuthResponse{Kind: rpc.AuthResponseAuthorizationCode, Value: "427"}
	if call.method != rpc.MethodAuthSubmit || !ok || params.TransactionID != "tx-review" || params.Response != want {
		t.Fatalf("request = %#v, want dalgona/auth/submit for tx-review with %#v", call, want)
	}
}

func TestLoginPanelManualCodeLocksWhileExchanging(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "chatgpt")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
		TransactionID: "tx-manual",
		State:         rpc.AuthStateWaiting,
		Challenge:     &rpc.AuthChallenge{Kind: rpc.AuthFlowManualCode, AuthorizationURL: "https://auth.example/start"},
	}})
	m, _ = drive(t, m, tea.PasteMsg{Content: "code-123#s1"})
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "loginSubmit", value: &rpc.AuthStatus{
		TransactionID: "tx-manual",
		State:         rpc.AuthStateExchanging,
	}})
	if m.login == nil || !m.login.submitting || m.loginTyping() {
		t.Fatalf("exchanging manualCode state: panel=%+v typing=%v, want submitting=true typing=false", m.login, m.loginTyping())
	}
	view := stripANSI(m.View().Content)
	assertContains(t, view, "https://auth.example/start", loginWaitingHint)
	if strings.Contains(view, "Code or URL: ") {
		t.Fatalf("exchanging manualCode kept the input dock open:\n%s", view)
	}
	before := len(caller.calls)
	m = typeText(t, m, "extra")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, command)
	if len(caller.calls) != before {
		t.Fatalf("enter while exchanging sent %#v, want no duplicate submit", caller.calls[before:])
	}
	m, command = drive(t, m, press(tea.KeyEscape, 0, ""))
	runPickCommand(t, m, command)
	last := caller.calls[len(caller.calls)-1]
	if last.method != rpc.MethodAuthCancel || last.params != (rpc.AuthTransactionParams{TransactionID: "tx-manual"}) {
		t.Fatalf("esc while exchanging sent %#v, want dalgona/auth/cancel tx-manual", last)
	}
}

func TestLoginPanelShellProviderOffersNoMethod(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "cursor")
	view := m.View().Content
	assertContains(t, view, "Run `dalgona login cursor` in a shell to sign in.")
	for _, method := range []string{"Browser", "Device code", "API key", "Sign out"} {
		if strings.Contains(view, method) {
			t.Fatalf("a shell provider offers %q:\n%s", method, view)
		}
	}
	before := len(caller.calls)
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runPickCommand(t, m, command)
	if len(caller.calls) != before {
		t.Fatalf("enter on a shell provider sent %d requests, want none: %+v", len(caller.calls)-before, caller.calls[before:])
	}
}

func TestLoginMethodsPanelScrollsToUnavailableNoteInShortWindow(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 10})
	m.executeSlash("login", "cursor")
	listed := &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
		Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"}, DisplayName: "Cursor", SignedIn: true, Flows: []string{},
	}}}
	m, _ = drive(t, m, resultMsg{op: "providers", value: listed})
	if m.login == nil || m.login.phase != loginMethods {
		t.Fatal("login panel did not reach the methods step")
	}
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	if got := stripANSI(m.View().Content); !strings.Contains(got, "dalgona login cursor") {
		t.Fatalf("shell sign-in guidance is unreachable in a short window:\n%s", got)
	}
}

func TestLoginPanelOAuthCompletes(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
		TransactionID: "tx-1", State: rpc.AuthStateWaiting,
		Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://auth.example/start"},
	}})
	assertContains(t, m.View().Content, "https://auth.example/start")
	m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"succeeded","success":true}`)))
	if m.login != nil {
		t.Fatal("login panel stayed open after the sign-in completed")
	}
	assertShown(t, m, "Signed in to chatgpt. Run /model to choose a model")
}

func TestLoginPanelCancelSendsCancel(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
		TransactionID: "tx-1", State: rpc.AuthStateWaiting,
		Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://auth.example/start"},
	}})
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runPickCommand(t, m, command)
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.AuthTransactionParams)
	if last.method != rpc.MethodAuthCancel || !ok || params.TransactionID != "tx-1" {
		t.Fatalf("last call = %s %#v, want dalgona/auth/cancel for tx-1", last.method, last.params)
	}
	if m.login != nil {
		t.Fatal("login panel stayed open after the cancel")
	}
}

func TestLoginEscDuringStartKeepsPanelUntilAnswer(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.login == nil {
		t.Fatal("login panel closed before the start call answered, so the cancel has no panel to wait on")
	}
	assertContains(t, m.View().Content, "Stopping sign-in")
}

func TestLoginEscDuringStartCancelsWhenStartAnswers(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, command := drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
		TransactionID: "tx-1", State: rpc.AuthStateWaiting,
		Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://auth.example/start"},
	}})
	m = runPickCommand(t, m, command)
	if len(caller.calls) != 1 {
		t.Fatalf("calls = %d, want one dalgona/auth/cancel", len(caller.calls))
	}
	last := caller.calls[0]
	params, ok := last.params.(rpc.AuthTransactionParams)
	if last.method != rpc.MethodAuthCancel || !ok || params.TransactionID != "tx-1" {
		t.Fatalf("call = %s %#v, want dalgona/auth/cancel for tx-1", last.method, last.params)
	}
	if strings.Contains(m.notice, "auth.example") {
		t.Fatalf("notice = %q, want no sign-in link after the cancel", m.notice)
	}
	if m.login != nil {
		t.Fatal("login panel stayed open after the cancel")
	}
}

func TestLoginKeyNeverRendered(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "sk-1234")
	view := m.View().Content
	assertContains(t, view, "API key: "+strings.Repeat("*", 7))
	if strings.Contains(view, "sk-1234") {
		t.Fatalf("view shows the typed key:\n%s", view)
	}
}

func TestLoginPanelSteady(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "")
	if got := len(m.dockLines()); got != 16 {
		t.Fatalf("dock has %d rows with the providers open, want 16", got)
	}
	down := make([]tea.KeyPressMsg, 50)
	for i := range down {
		down[i] = tea.KeyPressMsg{Code: tea.KeyDown}
	}
	m = assertSteadyDock(t, m, down)
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	typed := make([]tea.KeyPressMsg, 50)
	for i := range typed {
		typed[i] = press('k', 0, "k")
	}
	assertSteadyDock(t, m, typed)
}

func TestLoginCompletedReloadsTheModelList(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m, command := drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`)))
	m = runCommand(t, m, command, "a completed sign-in requested nothing")
	if len(caller.calls) != 1 || caller.calls[0].method != "model/list" {
		t.Fatalf("calls = %#v, want one model/list", caller.calls)
	}
	m, command = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-2","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"failed","success":false,"error":"bad token"}`)))
	if command != nil {
		drive(t, m, command())
	}
	if len(caller.calls) != 1 {
		t.Fatalf("calls = %#v, want no request after a failed sign-in", caller.calls)
	}
}

func TestLoginPanelSignsOut(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "openai")
	assertContains(t, stripANSI(m.View().Content), "Log in to openai", "API key", "Sign out")
	before := len(caller.calls)
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, command, "Enter on Sign out produced no command")
	if len(caller.calls) != before+1 {
		t.Fatalf("calls after Sign out = %#v, want one more", caller.calls[before:])
	}
	last := caller.calls[len(caller.calls)-1]
	wantTarget := rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}
	if params, ok := last.params.(rpc.AuthTargetParams); !ok || last.method != rpc.MethodAuthLogout || params.Target != wantTarget {
		t.Fatalf("sign-out call = %#v, want dalgona/auth/logout for openai", last)
	} else {
		assertOperationID(t, params.OperationID)
	}
	if want := "Signed out of openai. Run /login to sign in again"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	if m.login == nil || m.login.phase != loginProviders {
		t.Fatalf("panel after the sign-out = %#v, want the provider list", m.login)
	}
	assertContains(t, stripANSI(m.View().Content), "openai     Not signed in")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if strings.Contains(stripANSI(m.View().Content), "Sign out") {
		t.Fatalf("a signed-out provider offers Sign out:\n%s", m.View().Content)
	}
}

func TestLoginPanelOffersSignOutOnlyWhenSignedIn(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "anthropic")
	content := stripANSI(m.View().Content)
	assertContains(t, content, "Log in to anthropic", "API key")
	if strings.Contains(content, "Sign out") {
		t.Fatalf("a provider that is not signed in offers Sign out:\n%s", content)
	}
}

func TestLoginPanelSignsOutOfShellProvider(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m.executeSlash("login", "cursor")
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
		Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"}, DisplayName: "Cursor", SignedIn: true, Flows: []string{},
	}}}})
	assertContains(t, stripANSI(m.View().Content), "Sign out", "dalgona login cursor")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, command, "Enter on Sign out produced no command")
	last := caller.calls[len(caller.calls)-1]
	wantTarget := rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"}
	if params, ok := last.params.(rpc.AuthTargetParams); !ok || last.method != rpc.MethodAuthLogout || params.Target != wantTarget {
		t.Fatalf("sign-out call = %#v, want dalgona/auth/logout for cursor", last)
	}
}

func TestLoginPanelSignOutFailure(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "openai")
	m, _ = drive(t, m, resultMsg{op: "logout", text: "openai", err: errors.New("boom")})
	if m.login == nil || m.login.phase != loginMethods {
		t.Fatalf("panel after the failed sign-out = %#v, want the methods kept open", m.login)
	}
	assertContains(t, stripANSI(m.View().Content), "Sign out failed: boom", "Sign out")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertContains(t, stripANSI(m.View().Content), "openai     Signed in")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "logout", text: "openai", err: errors.New("boom")})
	if want := "Sign out failed: boom. Run /login to retry."; m.notice != want || !m.noticeError {
		t.Fatalf("notice after a failure with the panel closed = %q, want the error %q", m.notice, want)
	}
}

func requireLoginField(t *testing.T, m model, step string, phase loginPhase, key string) {
	t.Helper()
	if m.login == nil || m.login.phase != phase || m.input.field.value() != key {
		t.Fatalf("after %s: panel %#v with key %q, want phase %d with key %q", step, m.login, m.input.field.value(), phase, key)
	}
}

func TestLoginRefusedKeyKeepsFieldAndEscClearsIt(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "anthropic")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "sk-bad")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command == nil {
		t.Fatal("Enter on the key field sent no request")
	}
	m, _ = drive(t, m, resultMsg{op: "loginKeyStart", value: &rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateAwaitingInput}})
	m, _ = drive(t, m, resultMsg{op: "loginKeySubmit", value: &rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateFailed, Error: "401 invalid key"}})
	requireLoginField(t, m, "a refused key", loginAPIKey, "sk-bad")
	assertContains(t, stripANSI(m.View().Content), "API key", "anthropic", "401 invalid key")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	requireLoginField(t, m, "Esc on the key field", loginMethods, "")
	content := stripANSI(m.View().Content)
	assertContains(t, content, "Log in to anthropic", "API key")
	if strings.Contains(content, "401 invalid key") || strings.Contains(content, "sk-bad") {
		t.Fatalf("the methods view still shows the refused key or its error:\n%s", content)
	}
}
