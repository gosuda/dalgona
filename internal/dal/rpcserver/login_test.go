package rpcserver

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const loginKeyText = "sk-live-7f3a9c"

const rejectedText = "openai did not accept the API key; it was not saved"

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func readAuthFile(t *testing.T, home string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func startAPIKeyLogin(t *testing.T, c *wireClient, provider string) rpc.AuthStatus {
	t.Helper()
	var status rpc.AuthStatus
	c.ok(rpc.MethodAuthStart, rpc.AuthStartParams{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider},
		Flow:        rpc.AuthFlowAPIKey,
		OperationID: rpc.NewOperationID(),
	}, &status)
	if status.State != rpc.AuthStateAwaitingInput || status.Challenge == nil || status.Challenge.Kind != rpc.AuthFlowAPIKey {
		t.Fatalf("start %s = %+v, want awaitingInput apiKey challenge", provider, status)
	}
	return status
}

func submitAPIKeyLogin(t *testing.T, c *wireClient, txID, key string) rpc.AuthStatus {
	t.Helper()
	var status rpc.AuthStatus
	c.ok(rpc.MethodAuthSubmit, rpc.AuthSubmitParams{
		TransactionID: txID,
		Response:      rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key},
		OperationID:   rpc.NewOperationID(),
	}, &status)
	return status
}

func assertAuthCompleted(t *testing.T, c *wireClient, want rpc.AuthCompletedNotification) {
	t.Helper()
	note := c.await(rpc.MethodAuthCompleted, nil)
	var got rpc.AuthCompletedNotification
	if err := json.Unmarshal(note.Params, &got); err != nil {
		t.Fatalf("decode %s: %v", note.Params, err)
	}
	if got != want {
		t.Fatalf("auth completed = %+v, want %+v", got, want)
	}
}

func TestAPIKeyLoginVerifiesBeforeSaving(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	before := readAuthFile(t, r.home)
	first := startAPIKeyLogin(t, c, "openai")
	failed := submitAPIKeyLogin(t, c, first.TransactionID, "rejected-key")
	expect(t, failed.State == rpc.AuthStateFailed && failed.Error == rejectedText, "failed login status", failed)
	assertAuthCompleted(t, c, rpc.AuthCompletedNotification{
		TransactionID: first.TransactionID,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
		Provider:      "openai",
		State:         rpc.AuthStateFailed,
		Success:       false,
		Error:         rejectedText,
	})
	if !bytes.Equal(readAuthFile(t, r.home), before) {
		t.Fatal("a rejected API key changed auth.json")
	}
	second := startAPIKeyLogin(t, c, "openai")
	accepted := submitAPIKeyLogin(t, c, second.TransactionID, loginKeyText)
	expect(t, accepted.State == rpc.AuthStateSucceeded, "accepted login status", accepted)
	assertAuthCompleted(t, c, rpc.AuthCompletedNotification{
		TransactionID: second.TransactionID,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
		Provider:      "openai",
		State:         rpc.AuthStateSucceeded,
		Success:       true,
	})
	if !bytes.Contains(readAuthFile(t, r.home), []byte(loginKeyText)) {
		t.Fatal("an accepted API key was not stored")
	}
}

func TestAPIKeyLoginRefusesProviderWithoutAdapter(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	tx := startAPIKeyLogin(t, c, "anthropic")
	status := submitAPIKeyLogin(t, c, tx.TransactionID, loginKeyText)
	const wantErr = "anthropic did not accept the API key; it was not saved"
	expect(t, status.State == rpc.AuthStateFailed && status.Error == wantErr, "missing adapter login status", status)
	assertAuthCompleted(t, c, rpc.AuthCompletedNotification{
		TransactionID: tx.TransactionID,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
		Provider:      "anthropic",
		State:         rpc.AuthStateFailed,
		Success:       false,
		Error:         wantErr,
	})
	if bytes.Contains(readAuthFile(t, r.home), []byte(loginKeyText)) {
		t.Fatal("a key for a provider with no adapter was stored")
	}
}

func TestRunnerServiceKeyIsStoredUnchecked(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.ProvidersWithKey = func(provider, _ string) (*model.Registry, error) {
		registry := model.NewRegistry()
		return registry, registry.Register(provider, refusingProvider{})
	}
	reopen(t, r)
	c := r.connect()
	tx := startAPIKeyLogin(t, c, "cloudflare")
	status := submitAPIKeyLogin(t, c, tx.TransactionID, loginKeyText)
	expect(t, status.State == rpc.AuthStateSucceeded, "runner service login status", status)
	assertAuthCompleted(t, c, rpc.AuthCompletedNotification{
		TransactionID: tx.TransactionID,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cloudflare"},
		Provider:      "cloudflare",
		State:         rpc.AuthStateSucceeded,
		Success:       true,
	})
	if !bytes.Contains(readAuthFile(t, r.home), []byte(loginKeyText)) {
		t.Fatal("a runner service key was not stored")
	}
}

type refusingProvider struct{}

func (refusingProvider) Stream(context.Context, model.Request) (model.Stream, error) {
	return nil, errors.New("refused")
}

func (refusingProvider) Models(context.Context) ([]model.Model, error) {
	return nil, errors.New("refused")
}

func TestAPIKeyLoginRejectsMalformedInput(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	c.fails(rpc.MethodAuthStart, rpc.AuthStartParams{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"},
		Flow:        rpc.AuthFlowAPIKey,
		OperationID: rpc.NewOperationID(),
	}, rpc.CodeInvalidParams, "Cursor does not offer the apiKey flow here; choose one of: cursorDeepLink")
	tx := startAPIKeyLogin(t, c, "openai")
	bad := []struct {
		key     string
		message string
	}{
		{"", "response.value is empty; paste the full value"},
		{"sk-\x00x", "invalid text: response.value: disallowed_control"},
		{"sk-a\nb", "invalid text: response.value: line_break_not_allowed"},
		{strings.Repeat("a", apiKeyLimit+1), "invalid text: response.value: text_too_large"},
	}
	for _, tc := range bad {
		c.fails(rpc.MethodAuthSubmit, rpc.AuthSubmitParams{
			TransactionID: tx.TransactionID,
			Response:      rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: tc.key},
			OperationID:   rpc.NewOperationID(),
		}, rpc.CodeInvalidParams, tc.message)
	}
	if stored := readAuthFile(t, r.home); bytes.Contains(stored, []byte("sk-")) {
		t.Fatalf("a refused key reached the credential store: %s", stored)
	}
}

func TestAPIKeyNeverReachesLogsJournalOrModel(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.cfg.Logger = logger
	reopen(t, r)
	c := r.connectWith(ServeOptions{Logger: logger})
	tx := startAPIKeyLogin(t, c, "openai")
	status := submitAPIKeyLogin(t, c, tx.TransactionID, loginKeyText)
	expect(t, status.State == rpc.AuthStateSucceeded, "apiKey login status", status)
	c.await(rpc.MethodAuthCompleted, nil)
	var started rpc.ThreadStartResponse
	c.ok("thread/start", map[string]any{"cwd": r.cwd, "model": "gpt-test"}, &started)
	c.await("thread/started", nil)
	startTurn(t, c, started.Thread.ID, "my key is "+loginKeyText)
	c.collect()
	if strings.Contains(logs.String(), loginKeyText) {
		t.Fatal("the API key reached the logs")
	}
	assertKeyAbsentFromModel(t, r)
	assertKeyAbsentFromHome(t, r)
}

func assertKeyAbsentFromModel(t *testing.T, r *rig) {
	t.Helper()
	r.llm.mu.Lock()
	bodies := slices.Clone(r.llm.bodies)
	r.llm.mu.Unlock()
	if len(bodies) == 0 {
		t.Fatal("the fake model received no request")
	}
	for _, body := range bodies {
		if strings.Contains(body, loginKeyText) {
			t.Fatal("the API key reached a model request")
		}
	}
}

func assertKeyAbsentFromHome(t *testing.T, r *rig) {
	t.Helper()
	if err := errors.Join(r.host.Close(), r.cfg.Journal.Close()); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(r.home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		switch entry.Name() {
		case "auth.json", "secrets.json":
			return nil
		}
		raw, err := fs.ReadFile(root.FS(), path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte(loginKeyText)) {
			t.Fatalf("the API key reached %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAuthProvidersListFlowsAndSignedIn(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{Auth: NewAuthService(AuthServiceOptions{Loopback: true})})
	tx := startAPIKeyLogin(t, c, "openai")
	submitAPIKeyLogin(t, c, tx.TransactionID, loginKeyText)
	c.await(rpc.MethodAuthCompleted, nil)
	var list rpc.AuthProvidersResponse
	c.ok(rpc.MethodAuthProviders, map[string]any{}, &list)
	flows := map[string][]string{}
	signedIn := map[string]bool{}
	for _, item := range list.Targets {
		flows[item.Target.ID] = item.Flows
		signedIn[item.Target.ID] = item.SignedIn
	}
	want := map[string][]string{
		"anthropic":   {rpc.AuthFlowAPIKey, rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode},
		"antigravity": {rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode},
		"chatgpt":     {rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode, rpc.AuthFlowDeviceCode},
		"cloudflare":  {rpc.AuthFlowAPIKey},
		"commandcode": {rpc.AuthFlowAPIKey},
		"copilot":     {rpc.AuthFlowDeviceCode},
		"cursor":      {rpc.AuthFlowCursorDeepLink},
		"deepseek":    {rpc.AuthFlowAPIKey},
		"devin":       {rpc.AuthFlowAPIKey, rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode},
		"google":      {rpc.AuthFlowAPIKey},
		"kimi":        {rpc.AuthFlowAPIKey, rpc.AuthFlowDeviceCode},
		"minimax":     {rpc.AuthFlowAPIKey},
		"moonshot":    {rpc.AuthFlowAPIKey},
		"muse-code":   {rpc.AuthFlowAPIKey, rpc.AuthFlowDeviceCode},
		"openai":      {rpc.AuthFlowAPIKey},
		"opencode-go": {rpc.AuthFlowAPIKey},
		"openrouter":  {rpc.AuthFlowAPIKey, rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode},
		"qwen":        {rpc.AuthFlowAPIKey},
		"sandbox0":    {rpc.AuthFlowAPIKey},
		"sprites":     {rpc.AuthFlowAPIKey},
		"xai":         {rpc.AuthFlowAPIKey, rpc.AuthFlowDeviceCode},
		"zai":         {rpc.AuthFlowAPIKey, rpc.AuthFlowManualCode},
	}
	for _, id := range []string{"typesafe", "subq", "liquid", "baseten", "nace", "perplexity", "inception", "cloudflare-workers-ai"} {
		want[id] = []string{rpc.AuthFlowAPIKey}
	}
	if !reflect.DeepEqual(flows, want) {
		t.Fatalf("flows = %v, want %v", flows, want)
	}
	if !signedIn["openai"] || signedIn["anthropic"] {
		t.Fatalf("signed in = %v, want openai only", signedIn)
	}
}

func TestAuthProvidersOmitsBrowserCallbackWithoutLoopback(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{Auth: NewAuthService(AuthServiceOptions{Loopback: false})})
	var list rpc.AuthProvidersResponse
	c.ok(rpc.MethodAuthProviders, map[string]any{}, &list)
	for _, item := range list.Targets {
		if slices.Contains(item.Flows, rpc.AuthFlowBrowserCallback) {
			t.Fatalf("provider %s offered browserCallback without loopback: %v", item.Target.ID, item.Flows)
		}
	}
}

func newTestAuthTx(flow string) *authTransaction {
	return &authTransaction{
		flow:  flow,
		state: rpc.AuthStateWaiting,
		now:   time.Now,
		ready: make(chan struct{}),
		emit:  func(rpc.AuthCompletedNotification) {},
		stop:  func() {},
	}
}

func TestAuthChallengeRejectsUnsafeURLs(t *testing.T) {
	tx := newTestAuthTx(rpc.AuthFlowManualCode)
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,xss", "http://evil.example/cb"} {
		if err := tx.open(bad); err == nil {
			t.Fatalf("tx.open(%q) succeeded, want rejection", bad)
		}
	}
	for _, good := range []string{"https://auth.example/oauth", "http://localhost:8484/cb"} {
		if err := tx.open(good); err != nil {
			t.Fatalf("tx.open(%q) failed: %v", good, err)
		}
	}

	deviceTx := newTestAuthTx(rpc.AuthFlowDeviceCode)
	deviceTx.show("ABCD-1234", "javascript:alert(1)")
	if snap := deviceTx.snapshot(); snap.Challenge != nil && snap.Challenge.VerificationURL != "" {
		t.Fatalf("tx.show stored unsafe VerificationURL: %+v", snap.Challenge)
	}
	assertDeviceFlowRejectsJavascriptURI(t)
}

func assertDeviceFlowRejectsJavascriptURI(t *testing.T) {
	t.Helper()
	deviceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"device_auth_id":"dev-1","user_code":"ABCD-1234","verification_uri":"javascript:alert(1)","interval":60}`)
	}))
	t.Cleanup(deviceSrv.Close)
	lookup := func(id string) (oauth.Provider, bool) {
		provider, ok := oauth.ProviderByID(id)
		if id == "chatgpt" && ok {
			provider.DeviceURL = deviceSrv.URL
		}
		return provider, ok
	}
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{ProviderLookup: lookup})
	var started rpc.AuthStatus
	c.ok(rpc.MethodAuthStart, rpc.AuthStartParams{
		Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
		Flow:         rpc.AuthFlowDeviceCode,
		CallbackMode: rpc.AuthCallbackDevice,
		OperationID:  rpc.NewOperationID(),
	}, &started)
	note := c.await(rpc.MethodAuthCompleted, nil)
	var completed rpc.AuthCompletedNotification
	mustUnmarshal(t, note.Params, &completed)
	if completed.Success || completed.State != rpc.AuthStateFailed {
		t.Fatalf("device flow with javascript URI = %+v, want failed", completed)
	}
}

func TestAuthProvidersGroupedOrderAliasesAndKeyHints(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{Auth: NewAuthService(AuthServiceOptions{Loopback: true})})
	tx := startAPIKeyLogin(t, c, "openai")
	submitAPIKeyLogin(t, c, tx.TransactionID, loginKeyText)
	c.await(rpc.MethodAuthCompleted, nil)

	res := c.call(rpc.MethodAuthProviders, map[string]any{})
	if res.Error != nil {
		t.Fatalf("auth/providers failed: %+v", res.Error)
	}
	if err := validateDalgona(t, "dalgona.auth.providers.result.json", res.Result); err != nil {
		t.Fatalf("auth/providers schema rejected %s: %v", res.Result, err)
	}
	var list rpc.AuthProvidersResponse
	mustUnmarshal(t, res.Result, &list)
	assertGroupedAuthDescriptors(t, list.Targets)
}

func assertGroupedAuthDescriptors(t *testing.T, targets []rpc.AuthDescriptor) {
	t.Helper()
	wantTotal := len(auth.Providers()) + len(auth.RunnerServices())
	if len(targets) != wantTotal {
		t.Fatalf("targets = %d, want %d", len(targets), wantTotal)
	}
	byID := make(map[string]rpc.AuthDescriptor, len(targets))
	lastRank := -1
	for _, item := range targets {
		byID[item.Target.ID] = item
		rank := authGroupRank(item.Group)
		if rank < lastRank {
			t.Fatalf("target %s group %q appeared after higher-ranked group", item.Target.ID, item.Group)
		}
		lastRank = rank
		if item.DisplayName == "" || item.Order <= 0 {
			t.Fatalf("target %s missing metadata: displayName=%q order=%d", item.Target.ID, item.DisplayName, item.Order)
		}
	}
	assertSignedInAndSectionMetadata(t, byID)
	assertVendorHints(t, byID)
}

func assertVendorHints(t *testing.T, byID map[string]rpc.AuthDescriptor) {
	t.Helper()
	for vendor := range decide.Vendors() {
		if got := byID[vendor.ID].KeyHint; got != vendor.KeyHint {
			t.Errorf("%s key hint = %q, want %q", vendor.ID, got, vendor.KeyHint)
		}
	}
	for id, descriptor := range byID {
		if _, ok := decide.LookupVendor(id); !ok && descriptor.KeyHint != "" {
			t.Errorf("non-vendor %s has a key hint", id)
		}
	}
	if byID["cloudflare-workers-ai"].KeyHint != "Account ID, a colon, then the API token" {
		t.Error("Workers AI hint lacks the account and token format")
	}
}

func assertSignedInAndSectionMetadata(t *testing.T, byID map[string]rpc.AuthDescriptor) {
	t.Helper()
	assertOpenAISignedInDescriptor(t, byID["openai"])
	assertAnthropicAndChatGPTMetadata(t, byID["anthropic"], byID["chatgpt"])
	for _, runnerID := range auth.RunnerServices() {
		if byID[runnerID].Group != rpc.AuthGroupRunners {
			t.Fatalf("runner %s group = %q, want %q", runnerID, byID[runnerID].Group, rpc.AuthGroupRunners)
		}
	}
}

func assertOpenAISignedInDescriptor(t *testing.T, oai rpc.AuthDescriptor) {
	t.Helper()
	if oai.Group != rpc.AuthGroupSignedIn || !oai.SignedIn {
		t.Fatalf("openai descriptor = %+v, want signedIn", oai)
	}
	if len(oai.Slots) != 1 || !oai.Slots[0].Active || oai.Slots[0].Index != 0 {
		t.Fatalf("openai slots = %+v, want 1 active slot at index 0", oai.Slots)
	}
}

func assertAnthropicAndChatGPTMetadata(t *testing.T, ant, cg rpc.AuthDescriptor) {
	t.Helper()
	if ant.Group != rpc.AuthGroupProviders || !slices.Contains(ant.Aliases, "claudesub") {
		t.Fatalf("anthropic descriptor = %+v, want providers group with claudesub alias", ant)
	}
	if !slices.Contains(cg.Aliases, "codex") {
		t.Fatalf("chatgpt aliases = %v, want codex", cg.Aliases)
	}
}

func TestAuthMultiSlotAddAndSlotTargetedLogout(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	addOpenAISlot(t, c, "sk-live-slot-a")
	addOpenAISlot(t, c, "sk-live-slot-b")

	oai := lookupAuthDescriptor(t, c, "openai")
	assertTwoDistinctSlots(t, oai.Slots)
	assertInvalidSlotLogoutsRefused(t, c, oai.Slots[0].ID)

	logoutSlotByIndex(t, c, "openai", 0, true)
	remaining := lookupAuthDescriptor(t, c, "openai")
	if !remaining.SignedIn || len(remaining.Slots) != 1 || remaining.Slots[0].ID != oai.Slots[1].ID {
		t.Fatalf("remaining slots = %+v, want signedIn with second slot %q", remaining, oai.Slots[1].ID)
	}

	logoutSlotByTargetName(t, c, "openai", remaining.Slots[0].ID, false)
	final := lookupAuthDescriptor(t, c, "openai")
	if final.SignedIn || final.Group != rpc.AuthGroupProviders || len(final.Slots) != 0 {
		t.Fatalf("openai after removing all slots = %+v, want signed out in providers group", final)
	}
}

func assertTwoDistinctSlots(t *testing.T, slots []rpc.AuthSlotSummary) {
	t.Helper()
	if len(slots) != 2 {
		t.Fatalf("openai multi-slot = %+v, want 2 slots", slots)
	}
	if !slots[0].Active || slots[1].Active || slots[0].ID == slots[1].ID {
		t.Fatalf("openai multi-slot = %+v, want slot 0 active and distinct IDs", slots)
	}
}

func logoutSlotByIndex(t *testing.T, c *wireClient, provider string, index int, wantSignedIn bool) {
	t.Helper()
	var out rpc.AuthLogoutResponse
	c.ok(rpc.MethodAuthLogout, map[string]any{
		"target":      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider},
		"slot":        index,
		"operationId": rpc.NewOperationID(),
	}, &out)
	if out.SignedIn != wantSignedIn {
		t.Fatalf("slot %d logout signedIn = %v, want %v", index, out.SignedIn, wantSignedIn)
	}
}

func logoutSlotByTargetName(t *testing.T, c *wireClient, provider, slotID string, wantSignedIn bool) {
	t.Helper()
	var out rpc.AuthLogoutResponse
	c.ok(rpc.MethodAuthLogout, rpc.AuthTargetParams{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider, Name: slotID},
		OperationID: rpc.NewOperationID(),
	}, &out)
	if out.SignedIn != wantSignedIn {
		t.Fatalf("slot %s logout signedIn = %v, want %v", slotID, out.SignedIn, wantSignedIn)
	}
}

func addOpenAISlot(t *testing.T, c *wireClient, key string) {
	t.Helper()
	tx := startAPIKeyLogin(t, c, "openai")
	status := submitAPIKeyLogin(t, c, tx.TransactionID, key)
	expect(t, status.State == rpc.AuthStateSucceeded, "slot add status", status)
	c.await(rpc.MethodAuthCompleted, nil)
}

func lookupAuthDescriptor(t *testing.T, c *wireClient, id string) rpc.AuthDescriptor {
	t.Helper()
	var list rpc.AuthProvidersResponse
	c.ok(rpc.MethodAuthProviders, map[string]any{}, &list)
	for _, item := range list.Targets {
		if item.Target.Kind == rpc.AuthKindProvider && item.Target.ID == id {
			return item
		}
	}
	t.Fatalf("provider %q not found in auth/providers", id)
	return rpc.AuthDescriptor{}
}

func assertInvalidSlotLogoutsRefused(t *testing.T, c *wireClient, slotID string) {
	t.Helper()
	cases := []map[string]any{
		{"target": rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}, "slot": 99, "operationId": rpc.NewOperationID()},
		{"target": rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}, "slot": -1, "operationId": rpc.NewOperationID()},
		{"target": rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}, "slotId": "openai:missing", "operationId": rpc.NewOperationID()},
		{"target": rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"}, "slot": 0, "slotId": slotID, "operationId": rpc.NewOperationID()},
	}
	for _, params := range cases {
		res := c.call(rpc.MethodAuthLogout, params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("invalid slot logout %v = %+v, want invalid params", params, res.Error)
		}
	}
	if got := lookupAuthDescriptor(t, c, "openai"); len(got.Slots) != 2 {
		t.Fatalf("invalid slot logouts modified slots: %+v", got.Slots)
	}
}

func writeFakeClaudeAuthBinary(t *testing.T, script string) {
	t.Helper()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
}

func TestAuthAnthropicClaudeSubSignInAndNegativeControl(t *testing.T) {
	assertClaudeSubRejectedAuthFails(t)
	assertClaudeSubManualCodeSignInAndLogout(t)
}

func assertClaudeSubRejectedAuthFails(t *testing.T) {
	t.Helper()
	writeFakeClaudeAuthBinary(t, `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "auth" && "${2:-}" == "login" ]]; then
  echo "Login successful."
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "status" ]]; then
  echo '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","email":"bad@example.com"}'
  exit 0
fi
exit 1
`)
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{Auth: NewAuthService(AuthServiceOptions{Loopback: true})})
	var started rpc.AuthStatus
	c.ok(rpc.MethodAuthStart, rpc.AuthStartParams{
		Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
		Flow:         rpc.AuthFlowBrowserCallback,
		CallbackMode: rpc.AuthCallbackLoopback,
		OperationID:  rpc.NewOperationID(),
	}, &started)
	note := c.await(rpc.MethodAuthCompleted, nil)
	var completed rpc.AuthCompletedNotification
	mustUnmarshal(t, note.Params, &completed)
	if completed.Success || completed.State != rpc.AuthStateFailed {
		t.Fatalf("rejected claudesub auth = %+v, want failed", completed)
	}
	if desc := lookupAuthDescriptor(t, c, "anthropic"); desc.SignedIn {
		t.Fatalf("rejected claudesub login signed in anthropic: %+v", desc)
	}
}

func assertClaudeSubManualCodeSignInAndLogout(t *testing.T) {
	t.Helper()
	writeFakeClaudeAuthBinary(t, `#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "auth" && "${2:-}" == "login" ]]; then
  printf "If the browser didn't open, visit: https://claude.ai/oauth/authorize?client_id=test\n"
  read -r code
  if [[ "$code" != "claudesub-code-99" ]]; then
    echo "OAuth login failed" >&2
    exit 1
  fi
  echo "Login successful."
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "status" ]]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"sub@example.com","orgId":"org-1","orgName":"Claude Org","subscriptionType":"max"}'
  exit 0
fi
if [[ "${1:-}" == "auth" && "${2:-}" == "logout" ]]; then
  exit 0
fi
exit 1
`)
	r := newRig(t, config.ApprovalAuto)
	c := r.connectWith(ServeOptions{Auth: NewAuthService(AuthServiceOptions{Loopback: false})})
	var started rpc.AuthStatus
	c.ok(rpc.MethodAuthStart, rpc.AuthStartParams{
		Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
		Flow:         rpc.AuthFlowManualCode,
		CallbackMode: rpc.AuthCallbackManual,
		OperationID:  rpc.NewOperationID(),
	}, &started)
	if started.State != rpc.AuthStateWaiting || started.Challenge == nil || !strings.HasPrefix(started.Challenge.AuthorizationURL, "https://claude.ai/") {
		t.Fatalf("claudesub manual start = %+v, want waiting with claude.ai challenge", started)
	}
	var submitted rpc.AuthStatus
	c.ok(rpc.MethodAuthSubmit, rpc.AuthSubmitParams{
		TransactionID: started.TransactionID,
		Response:      rpc.AuthResponse{Kind: rpc.AuthResponseAuthorizationCode, Value: "claudesub-code-99"},
		OperationID:   rpc.NewOperationID(),
	}, &submitted)
	assertAuthCompleted(t, c, rpc.AuthCompletedNotification{
		TransactionID: started.TransactionID,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
		Provider:      "anthropic",
		State:         rpc.AuthStateSucceeded,
		Success:       true,
	})
	assertClaudeSubSignedInDescriptor(t, lookupAuthDescriptor(t, c, "anthropic"))
	var out rpc.AuthLogoutResponse
	c.ok(rpc.MethodAuthLogout, rpc.AuthTargetParams{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
		OperationID: rpc.NewOperationID(),
	}, &out)
	if out.SignedIn {
		t.Fatalf("anthropic logout = %+v, want signedIn false", out)
	}
}

func assertClaudeSubSignedInDescriptor(t *testing.T, desc rpc.AuthDescriptor) {
	t.Helper()
	if !desc.SignedIn || desc.Group != rpc.AuthGroupSignedIn || desc.AccountLabel != "sub@example.com" {
		t.Fatalf("anthropic after claudesub login = %+v", desc)
	}
	if len(desc.Slots) != 1 || desc.Slots[0].Kind != "claudesub" {
		t.Fatalf("anthropic claudesub slots = %+v", desc.Slots)
	}
}
