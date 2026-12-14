package rpcserver

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	boxTokenEnvironment = "DALGONA_BOX_TOKEN" //nolint:gosec // environment variable name, not a credential value
	authConnectionLimit = 4
	authSetupMargin     = time.Minute
	apiKeyLimit         = 4096
	pastedLimit         = 16384
)

type authProviderMeta struct {
	displayName string
	order       int
	aliases     []string
}

var (
	authFlowOrder = []string{
		rpc.AuthFlowAPIKey,
		rpc.AuthFlowBrowserCallback,
		rpc.AuthFlowManualCode,
		rpc.AuthFlowDeviceCode,
		rpc.AuthFlowCursorDeepLink,
	}
	authCallbackModes = map[string]string{
		rpc.AuthFlowBrowserCallback: rpc.AuthCallbackLoopback,
		rpc.AuthFlowManualCode:      rpc.AuthCallbackManual,
		rpc.AuthFlowDeviceCode:      rpc.AuthCallbackDevice,
	}
	defaultAuthWindows = map[string]time.Duration{
		rpc.AuthFlowAPIKey:          2 * time.Minute,
		rpc.AuthFlowBrowserCallback: 2 * time.Minute,
		rpc.AuthFlowManualCode:      2 * time.Minute,
		rpc.AuthFlowDeviceCode:      15 * time.Minute,
		rpc.AuthFlowCursorDeepLink:  25 * time.Minute,
	}
	authProviderCatalog = map[string]authProviderMeta{
		"anthropic":   {displayName: "Anthropic", order: 1, aliases: []string{"claude", "claudesub", "claude-code"}},
		"openai":      {displayName: "OpenAI", order: 2, aliases: []string{"gpt"}},
		"chatgpt":     {displayName: "ChatGPT", order: 3, aliases: []string{"codex", "openai-codex"}},
		"google":      {displayName: "Google Gemini", order: 4, aliases: []string{"gemini", "google-gemini"}},
		"cursor":      {displayName: "Cursor", order: 5, aliases: []string{"cursor-cli"}},
		"copilot":     {displayName: "GitHub Copilot", order: 6, aliases: []string{"github", "github-copilot"}},
		"antigravity": {displayName: "Antigravity", order: 7, aliases: []string{"google-antigravity"}},
		"xai":         {displayName: "xAI Grok", order: 8, aliases: []string{"grok", "xai-grok"}},
		"openrouter":  {displayName: "OpenRouter", order: 9, aliases: []string{"or"}},
		"deepseek":    {displayName: "DeepSeek", order: 10, aliases: []string{"ds"}},
		"devin":       {displayName: "Devin", order: 11, aliases: []string{"cognition"}},
		"muse-code":   {displayName: "Muse Code", order: 12, aliases: []string{"meta", "muse"}},
		"zai":         {displayName: "Z.AI", order: 13, aliases: []string{"z.ai", "zhipu", "glm"}},
		"kimi":        {displayName: "Kimi Code", order: 14, aliases: []string{"kimi-code", "kimi-for-coding"}},
		"moonshot":    {displayName: "Moonshot", order: 15, aliases: []string{"kimi-api"}},
		"qwen":        {displayName: "Qwen", order: 16, aliases: []string{"dashscope", "alibaba", "bailian"}},
		"minimax":     {displayName: "MiniMax", order: 17, aliases: []string{"minimaxi"}},
		"commandcode": {displayName: "Command Code", order: 18, aliases: []string{"command-code"}},
		"opencode-go": {displayName: "OpenCode Go", order: 19, aliases: []string{"opencode"}},
		"cloudflare":  {displayName: "Cloudflare", order: 100, aliases: []string{"cf", "workers"}},
		"sandbox0":    {displayName: "sandbox0", order: 101, aliases: []string{"s0"}},
		"sprites":     {displayName: "Sprites", order: 102, aliases: []string{"fly", "fly-sprites"}},
	}
)

type (
	AuthPrompt struct {
		Open  func(url string) error
		Paste func(ctx context.Context) (string, error)
		Show  func(code, verificationURL string)
	}
	AuthWork        func(ctx context.Context, prompt AuthPrompt) error
	AuthTargetEntry struct {
		Descriptor rpc.AuthDescriptor
		Key        string
		Workers    map[string]AuthWork
		SaveKey    func(ctx context.Context, key string) error
		Forget     func() error
	}
	AuthTargetCatalog interface {
		List(ctx context.Context, host *agent.Host, threadID string, loopback bool) ([]AuthTargetEntry, error)
		Resolve(ctx context.Context, host *agent.Host, target rpc.AuthTarget, loopback bool) (AuthTargetEntry, bool, error)
	}
	AuthServiceOptions struct {
		ProviderLookup func(string) (oauth.Provider, bool)
		Catalog        AuthTargetCatalog
		Now            func() time.Time
		Logger         *slog.Logger
		Loopback       bool
		Windows        map[string]time.Duration
	}
)

type oauthRun func(ctx context.Context, prompt AuthPrompt) (oauth.Token, error)

type (
	rawAuthStartParams struct {
		Target       *rpc.AuthTarget `json:"target"`
		Flow         string          `json:"flow"`
		CallbackMode jsontext.Value  `json:"callbackMode"`
	}
	rawAuthSubmitParams struct {
		TransactionID string            `json:"transactionId"`
		Response      *rpc.AuthResponse `json:"response"`
	}
	rawAuthTargetParams struct {
		Target *rpc.AuthTarget `json:"target"`
		Slot   *int            `json:"slot"`
		SlotID string          `json:"slotId"`
	}
	authSlotSelector struct {
		hasIndex bool
		index    int
		slotID   string
	}
)

type authTransaction struct {
	id, connection, key, flow, label string
	target                           rpc.AuthTarget
	created, expires                 time.Time
	window                           time.Duration
	saveKey                          func(ctx context.Context, key string) error
	now                              func() time.Time
	emit                             func(rpc.AuthCompletedNotification)
	pasted                           chan string
	ready                            chan struct{}
	work                             context.Context
	stop                             context.CancelFunc
	release                          func() bool
	mu                               sync.Mutex
	state, failure                   string
	challenge                        *rpc.AuthChallenge
	challengeEnd                     time.Time
	advertised                       *url.URL
	signalled                        bool
	notified                         bool
}

type AuthService struct {
	lookup       func(string) (oauth.Provider, bool)
	customLookup bool
	catalog      AuthTargetCatalog
	now          func() time.Time
	log          *slog.Logger
	loopback     bool
	windows      map[string]time.Duration
	mu           sync.Mutex
	transactions map[string]*authTransaction
}

func AuthWindow(flow string) time.Duration { return defaultAuthWindows[flow] }

func NewAuthService(opts AuthServiceOptions) *AuthService {
	lookup := opts.ProviderLookup
	customLookup := lookup != nil
	if lookup == nil {
		lookup = oauth.ProviderByID
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	windows := maps.Clone(defaultAuthWindows)
	maps.Copy(windows, opts.Windows)
	return &AuthService{
		lookup:       lookup,
		customLookup: customLookup,
		catalog:      opts.Catalog,
		now:          now,
		log:          cmp.Or(opts.Logger, slog.Default()),
		loopback:     opts.Loopback,
		windows:      windows,
		transactions: map[string]*authTransaction{},
	}
}

func defaultAuthService(opts ServeOptions, logger *slog.Logger) *AuthService {
	if opts.Auth != nil {
		return opts.Auth
	}
	return NewAuthService(AuthServiceOptions{
		ProviderLookup: opts.ProviderLookup,
		Logger:         logger,
		Loopback:       os.Getenv(boxTokenEnvironment) == "",
	})
}

func authMethods() map[string]method {
	return map[string]method{
		rpc.MethodAuthProviders: deadline(MetadataDeadline, (*server).authProviders),
		rpc.MethodAuthStart:     liveOperationMethod(withOperation(rpc.MethodAuthStart, (*server).authStart), (*server).authLiveStatus),
		rpc.MethodAuthSubmit:    liveOperationMethod(withOperation(rpc.MethodAuthSubmit, (*server).authSubmit), (*server).authLiveStatus),
		rpc.MethodAuthStatus:    (*server).authStatus,
		rpc.MethodAuthCancel:    (*server).authCancel,
		rpc.MethodAuthLogout:    withOperation(rpc.MethodAuthLogout, (*server).authLogout),
	}
}

func (s *server) authLiveStatus(_ context.Context, result jsontext.Value) (jsontext.Value, error) {
	status, err := decodeNative[rpc.AuthStatus](result)
	if err != nil {
		return nil, err
	}
	status.Challenge = nil
	if liveAuthState(status.State) {
		if tx, findErr := s.auth.find(s.connection, status.TransactionID); findErr == nil {
			status.Challenge = tx.snapshot().Challenge
		}
	}
	return encodeNative(status)
}

func (s *server) authProviders(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rpc.AuthProvidersParams](params)
	if err != nil {
		return nil, err
	}
	ids := providerTargetIDs()
	targets := make([]rpc.AuthDescriptor, 0, len(ids))
	for _, id := range ids {
		entry, entryErr := s.auth.providerEntry(s.host, id)
		if entryErr != nil {
			return nil, entryErr
		}
		targets = append(targets, entry.Descriptor)
	}
	slices.SortFunc(targets, compareAuthDescriptors)
	if s.auth.catalog != nil {
		extra, listErr := s.auth.catalog.List(ctx, s.host, p.ThreadID, s.auth.loopback)
		if listErr != nil {
			return nil, listErr
		}
		for _, entry := range extra {
			targets = append(targets, finalizeAuthEntry(entry).Descriptor)
		}
	}
	return encodeNative(rpc.AuthProvidersResponse{Targets: targets})
}

func (s *server) authStart(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rawAuthStartParams](params)
	if err != nil {
		return nil, err
	}
	if modeErr := checkCallbackMode(p.Flow, p.CallbackMode); modeErr != nil {
		return nil, modeErr
	}
	if p.Target == nil {
		return nil, invalidNative("target is required")
	}
	entry, err := s.auth.resolve(ctx, s.host, *p.Target)
	if err != nil {
		return nil, err
	}
	if flowErr := entryOffers(entry, p.Flow); flowErr != nil {
		return nil, flowErr
	}
	tx, err := s.auth.begin(s, entry, p.Flow)
	if err != nil {
		return nil, err
	}
	status := tx.await(ctx)
	status.Challenge = nil
	return encodeNative(status)
}

func (s *server) authSubmit(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rawAuthSubmitParams](params)
	if err != nil {
		return nil, err
	}
	if p.Response == nil {
		return nil, invalidNative("response is required")
	}
	tx, err := s.auth.find(s.connection, p.TransactionID)
	if err != nil {
		return nil, err
	}
	var status rpc.AuthStatus
	switch tx.flow {
	case rpc.AuthFlowAPIKey:
		status, err = tx.submitKey(*p.Response)
	case rpc.AuthFlowManualCode:
		status, err = tx.submitPaste(*p.Response)
	default:
		err = invalidNative("a " + tx.flow + " login accepts no response; the provider completes it")
	}
	if err != nil {
		return nil, err
	}
	status.Challenge = nil
	return encodeNative(status)
}

func (s *server) authStatus(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rpc.AuthTransactionParams](params)
	if err != nil {
		return nil, err
	}
	tx, err := s.auth.find(s.connection, p.TransactionID)
	if err != nil {
		return nil, err
	}
	return encodeNative(tx.snapshot())
}

func (s *server) authCancel(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rpc.AuthTransactionParams](params)
	if err != nil {
		return nil, err
	}
	outcome := rpc.AuthCancelNotFound
	if tx, findErr := s.auth.find(s.connection, p.TransactionID); findErr == nil {
		outcome = tx.cancelRequest()
	}
	return encodeNative(rpc.AuthCancelResponse{Status: outcome})
}

func (s *server) authLogout(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rawAuthTargetParams](params)
	if err != nil {
		return nil, err
	}
	if p.Target == nil {
		return nil, invalidNative("target is required")
	}
	selector, err := parseSlotSelector(p)
	if err != nil {
		return nil, err
	}
	entry, err := s.auth.resolve(ctx, s.host, *p.Target)
	if err != nil {
		return nil, err
	}
	if entry.Forget == nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, entry.Descriptor.UnavailableReason)
	}
	if err := s.forgetAuthTarget(ctx, *p.Target, entry, selector); err != nil {
		return nil, err
	}
	return encodeNative(rpc.AuthLogoutResponse{SignedIn: s.providerSignedIn(*p.Target)})
}

func (s *server) providerSignedIn(target rpc.AuthTarget) bool {
	if target.Kind != rpc.AuthKindProvider {
		return false
	}
	store := s.host.Auth()
	if store == nil {
		return false
	}
	signedIn, _, _ := providerAccount(store, target.ID)
	return signedIn
}

func (s *server) forgetAuthTarget(ctx context.Context, target rpc.AuthTarget, entry AuthTargetEntry, selector authSlotSelector) error {
	if target.Kind == rpc.AuthKindProvider {
		return s.auth.logoutProvider(ctx, s.host, target.ID, selector)
	}
	return entry.Forget()
}

func (a *AuthService) resolve(ctx context.Context, host *agent.Host, target rpc.AuthTarget) (AuthTargetEntry, error) {
	if target.Kind == rpc.AuthKindProvider {
		return a.providerEntry(host, target.ID)
	}
	if a.catalog != nil {
		entry, ok, err := a.catalog.Resolve(ctx, host, target, a.loopback)
		if err != nil {
			return AuthTargetEntry{}, err
		}
		if ok {
			return finalizeAuthEntry(entry), nil
		}
	}
	return AuthTargetEntry{}, invalidNative("target kind must be provider, mcp, or reporter")
}

func (a *AuthService) providerEntry(host *agent.Host, id string) (AuthTargetEntry, error) {
	if !slices.Contains(providerTargetIDs(), id) {
		return AuthTargetEntry{}, invalidNative("unknown provider " + id + "; known providers: " + strings.Join(providerTargetIDs(), ", "))
	}
	meta := authProviderMetaOf(id)
	entry := NewAuthTargetEntry(rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: id}, "provider/"+id, meta.displayName)
	entry.Descriptor.Order = meta.order
	if vendor, ok := decide.LookupVendor(id); ok {
		entry.Descriptor.KeyHint = vendor.KeyHint
	}
	entry.Descriptor.Aliases = slices.Clone(meta.aliases)
	entry.Descriptor.Group = providerGroup(id, false)
	store := host.Auth()
	if store == nil {
		entry.Descriptor.UnavailableReason = "the credential store is not available"
		return entry, nil
	}
	signedIn, accountLabel, slots := providerAccount(store, id)
	entry.Descriptor.SignedIn = signedIn
	entry.Descriptor.AccountLabel = accountLabel
	entry.Descriptor.Slots = slots
	entry.Descriptor.Group = providerGroup(id, signedIn)
	entry.Forget = func() error {
		return a.logoutProvider(context.Background(), host, id, authSlotSelector{})
	}
	if slices.Contains(auth.APIKeyProviders(), id) || slices.Contains(auth.RunnerServices(), id) {
		entry.SaveKey = saveProviderKey(host, store, id)
	}
	a.attachProviderWorkers(host, store, id, &entry)
	return finalizeAuthEntry(entry), nil
}

func (a *AuthService) attachProviderWorkers(host *agent.Host, store *auth.Store, id string, entry *AuthTargetEntry) {
	if id == "anthropic" && !a.customLookup {
		entry.Workers[rpc.AuthFlowManualCode] = commitClaudeSub(host, store, claudesub.LoginMethodCopyCode)
		if a.loopback {
			entry.Workers[rpc.AuthFlowBrowserCallback] = commitClaudeSub(host, store, claudesub.LoginMethodBrowser)
		}
		return
	}
	if definition, ok := a.oauthDefinition(id); ok {
		for flow, run := range a.oauthRuns(definition) {
			entry.Workers[flow] = commitProvider(store, id, run)
		}
	}
}

func (a *AuthService) oauthDefinition(id string) (oauth.Provider, bool) {
	if !slices.Contains(auth.OAuthProviders(), id) {
		return oauth.Provider{}, false
	}
	return a.lookup(id)
}

func saveProviderKey(host *agent.Host, store *auth.Store, id string) func(context.Context, string) error {
	return func(ctx context.Context, key string) error {
		vendor, _ := decide.LookupVendor(id)
		if vendor.DecisionsOnly {
			if _, busy := activeDeciderProbes.LoadOrStore(host, &deciderProbe{selected: vendor.Spec()}); busy {
				return errors.New("another decision check is running, try again")
			}
			defer activeDeciderProbes.Delete(host)
			if err := vendor.CheckKey(ctx, key); err != nil {
				return err
			}
		} else if slices.Contains(auth.APIKeyProviders(), id) && host.VerifyAPIKey(ctx, id, key) != nil {
			return errors.New(id + " did not accept the API key; it was not saved")
		}
		return store.AddSlot(id, auth.Credential{Type: "api_key", Key: key})
	}
}

func (a *AuthService) oauthRuns(definition oauth.Provider) map[string]oauthRun {
	runs := map[string]oauthRun{}
	if definition.RedirectHost != "" || definition.RedirectURI != "" {
		pkce := func(ctx context.Context, prompt AuthPrompt) (oauth.Token, error) {
			return oauth.PKCE(ctx, definition, prompt.Open, prompt.Paste)
		}
		runs[rpc.AuthFlowManualCode] = pkce
		if a.loopback && definition.RedirectHost != "" {
			runs[rpc.AuthFlowBrowserCallback] = pkce
		}
	}
	if definition.DeviceURL != "" {
		runs[rpc.AuthFlowDeviceCode] = func(ctx context.Context, prompt AuthPrompt) (oauth.Token, error) {
			return oauth.DeviceCode(ctx, definition, prompt.Show)
		}
	}
	if definition.PollURL != "" {
		runs[rpc.AuthFlowCursorDeepLink] = func(ctx context.Context, prompt AuthPrompt) (oauth.Token, error) {
			return oauth.CursorPoll(ctx, definition, prompt.Open, nil)
		}
	}
	return runs
}

func commitProvider(store *auth.Store, id string, run oauthRun) AuthWork {
	return func(ctx context.Context, prompt AuthPrompt) error {
		token, err := run(ctx, prompt)
		if err != nil {
			return err
		}
		credential := auth.Credential{
			Type:    "oauth",
			Access:  token.Access,
			Refresh: token.Refresh,
			Account: token.Account,
			Email:   token.Email,
			OrgID:   token.OrgID,
			OrgName: token.OrgName,
		}
		if !token.Expires.IsZero() {
			credential.Expires = token.Expires.UTC().Format(time.RFC3339)
		}
		return store.AddSlot(id, credential)
	}
}

func commitClaudeSub(host *agent.Host, store *auth.Store, method claudesub.LoginMethod) AuthWork {
	return func(ctx context.Context, prompt AuthPrompt) error {
		baseDir := claudesubConfigDir(host, store)
		stageDir, err := claudesub.PrepareSlotStageDir(baseDir)
		if err != nil {
			return err
		}
		promoted := false
		defer func() {
			if !promoted {
				_ = os.RemoveAll(stageDir)
			}
		}()
		status, err := runClaudeSubLogin(ctx, stageDir, method, prompt)
		if err != nil {
			return err
		}
		cred := claudeSubCredential(status)
		if promoteErr := claudesub.PromoteSlotDir(stageDir, claudesub.SlotConfigDir(baseDir, cred.IdentityKey())); promoteErr != nil {
			return promoteErr
		}
		promoted = true
		return store.AddSlot("anthropic", cred)
	}
}

func runClaudeSubLogin(ctx context.Context, stageDir string, method claudesub.LoginMethod, prompt AuthPrompt) (claudesub.AuthStatus, error) {
	loginCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var openOnce sync.Once
	var openErrMu sync.Mutex
	var openErr error
	emitURL := func(link string) {
		openOnce.Do(func() {
			if urlOpenErr := prompt.Open(link); urlOpenErr != nil {
				openErrMu.Lock()
				openErr = urlOpenErr
				openErrMu.Unlock()
				cancel()
			}
		})
	}
	codeCh := claudeSubCodeChannel(loginCtx, method, prompt.Paste)
	status, err := claudesub.Login(loginCtx, claudesub.LoginOptions{
		ConfigDir: stageDir,
		Method:    method,
		OnURL:     emitURL,
		OnManual:  emitURL,
		CodeInput: codeCh,
	})
	openErrMu.Lock()
	urlErr := openErr
	openErrMu.Unlock()
	if urlErr != nil {
		return claudesub.AuthStatus{}, urlErr
	}
	return status, err
}

func claudeSubCredential(status claudesub.AuthStatus) auth.Credential {
	accountID := ""
	if strings.TrimSpace(status.Email) == "" && strings.TrimSpace(status.OrgID) == "" {
		accountID = claudesub.NewSlotID()
	}
	return auth.Credential{
		Type:      "claudesub",
		Access:    "claudesub",
		Account:   cmp.Or(status.SubscriptionType, "claude.ai"),
		AccountID: accountID,
		Email:     status.Email,
		OrgID:     status.OrgID,
		OrgName:   status.OrgName,
		Source:    "claudesub",
	}
}

func claudeSubCodeChannel(ctx context.Context, method claudesub.LoginMethod, paste func(context.Context) (string, error)) <-chan string {
	if method != claudesub.LoginMethodCopyCode || paste == nil {
		return nil
	}
	ch := make(chan string, 1)
	go func() {
		pasted, err := paste(ctx)
		if err != nil || pasted == "" {
			return
		}
		select {
		case ch <- pasted:
		case <-ctx.Done():
		}
	}()
	return ch
}

func claudesubConfigDir(host *agent.Host, store *auth.Store) string {
	home := ""
	if host != nil {
		home = host.Config().Home
	}
	if home == "" && store != nil {
		home = store.Dir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "claudesub")
}

func hasClaudeSubSlot(ctx context.Context, store *auth.Store, provider string) bool {
	if store == nil || provider != "anthropic" {
		return false
	}
	slots, err := store.StoredSlots(ctx, provider)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(slots, func(c auth.Credential) bool {
		return c.Type == "claudesub" || c.Source == "claudesub"
	})
}

func (a *AuthService) begin(s *server, entry AuthTargetEntry, flow string) (*authTransaction, error) {
	tx := a.newTransaction(s, entry, flow)
	if err := a.admit(tx); err != nil {
		tx.stop()
		return nil, err
	}
	tx.release = context.AfterFunc(s.ctx, func() { a.drop(tx.id) })
	context.AfterFunc(tx.work, tx.lapse)
	if flow != rpc.AuthFlowAPIKey {
		go a.run(tx, entry.Workers[flow])
	}
	return tx, nil
}

func (a *AuthService) newTransaction(s *server, entry AuthTargetEntry, flow string) *authTransaction {
	now := a.now()
	window := a.windows[flow]
	lifetime := window
	if flow != rpc.AuthFlowAPIKey {
		lifetime += authSetupMargin
	}
	work, stop := context.WithTimeout(s.ctx, lifetime)
	tx := &authTransaction{
		id: "auth-" + rand.Text(), connection: s.connection, key: entry.Key, flow: flow,
		label: entry.Descriptor.DisplayName, target: entry.Descriptor.Target, created: now, expires: now.Add(lifetime),
		window: window, saveKey: entry.SaveKey, now: a.now, emit: a.emitter(s),
		pasted: make(chan string, 1), ready: make(chan struct{}),
		work: work, stop: stop, release: func() bool { return false }, state: rpc.AuthStateWaiting,
	}
	if flow == rpc.AuthFlowAPIKey {
		tx.state = rpc.AuthStateAwaitingInput
		tx.challengeEnd = tx.expires
		tx.challenge = &rpc.AuthChallenge{Kind: rpc.AuthFlowAPIKey, Prompt: "Paste the " + tx.label + " API key", ExpiresAt: rpc.FormatTimestamp(tx.expires)}
		tx.signal()
	}
	return tx
}

func (a *AuthService) emitter(s *server) func(rpc.AuthCompletedNotification) {
	return func(note rpc.AuthCompletedNotification) {
		params, err := rpc.Marshal(note)
		if err == nil {
			err = s.conn.Notify(rpc.MethodAuthCompleted, params)
		}
		if err != nil {
			a.log.Debug("auth: login completion notice not delivered", "provider", note.Provider, "error", err)
		}
	}
}

func (a *AuthService) run(tx *authTransaction, work AuthWork) {
	defer tx.stop()
	tx.finish(work(tx.work, tx.prompt()))
}

func (a *AuthService) admit(tx *authTransaction) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var mine []*authTransaction
	for _, other := range a.transactions {
		if other.key == tx.key && other.live() {
			return nativeFailure(rpc.ErrorBusy, "a login for "+tx.label+" is already in progress; cancel it before you start another")
		}
		if other.connection == tx.connection {
			mine = append(mine, other)
		}
	}
	if err := a.evict(mine); err != nil {
		return err
	}
	a.transactions[tx.id] = tx
	return nil
}

func (a *AuthService) evict(mine []*authTransaction) error {
	active := 0
	for _, tx := range mine {
		if tx.live() {
			active++
		}
	}
	if active >= authConnectionLimit {
		return nativeFailure(rpc.ErrorLimitExceeded, "this connection already runs 4 logins; cancel one before you start another")
	}
	finished := slices.DeleteFunc(mine, (*authTransaction).live)
	slices.SortFunc(finished, func(x, y *authTransaction) int { return x.created.Compare(y.created) })
	for _, tx := range finished[:max(0, len(finished)+active+1-authConnectionLimit)] {
		delete(a.transactions, tx.id)
		tx.release()
		tx.stop()
	}
	return nil
}

func (a *AuthService) drop(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.transactions, id)
}

func (a *AuthService) find(connection, id string) (*authTransaction, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	tx, ok := a.transactions[id]
	if !ok || tx.connection != connection {
		return nil, nativeFailure(rpc.ErrorNotFound, "the login transaction is not open on this connection; start a new login")
	}
	return tx, nil
}

func NewAuthTargetEntry(target rpc.AuthTarget, key, displayName string) AuthTargetEntry {
	return AuthTargetEntry{
		Descriptor: rpc.AuthDescriptor{Target: target, DisplayName: displayName, Flows: []string{}},
		Key:        key,
		Workers:    map[string]AuthWork{},
	}
}

func finalizeAuthEntry(entry AuthTargetEntry) AuthTargetEntry {
	flows := []string{}
	for _, flow := range authFlowOrder {
		_, worker := entry.Workers[flow]
		if worker || (flow == rpc.AuthFlowAPIKey && entry.SaveKey != nil) {
			flows = append(flows, flow)
		}
	}
	entry.Descriptor.Flows = flows
	return entry
}

func entryOffers(entry AuthTargetEntry, flow string) error {
	if slices.Contains(entry.Descriptor.Flows, flow) {
		return nil
	}
	if entry.Descriptor.UnavailableReason != "" {
		return invalidNative(entry.Descriptor.DisplayName + " login is unavailable: " + entry.Descriptor.UnavailableReason)
	}
	return invalidNative(entry.Descriptor.DisplayName + " does not offer the " + flow + " flow here; choose one of: " + strings.Join(entry.Descriptor.Flows, ", "))
}

func (tx *authTransaction) submitKey(response rpc.AuthResponse) (rpc.AuthStatus, error) {
	if response.Kind != rpc.AuthResponseAPIKey {
		return rpc.AuthStatus{}, invalidNative("an apiKey login accepts only response.kind apiKey")
	}
	if err := checkAuthText(response.Value, apiKeyLimit); err != nil {
		return rpc.AuthStatus{}, err
	}
	if err := tx.claim(rpc.AuthStateAwaitingInput); err != nil {
		return rpc.AuthStatus{}, err
	}
	tx.finish(tx.saveKey(tx.work, response.Value))
	tx.stop()
	return tx.snapshot(), nil
}

func (tx *authTransaction) submitPaste(response rpc.AuthResponse) (rpc.AuthStatus, error) {
	if err := checkAuthText(response.Value, pastedLimit); err != nil {
		return rpc.AuthStatus{}, err
	}
	if err := tx.checkPasted(response); err != nil {
		return rpc.AuthStatus{}, err
	}
	if err := tx.claim(rpc.AuthStateWaiting); err != nil {
		return rpc.AuthStatus{}, err
	}
	tx.pasted <- response.Value
	return tx.snapshot(), nil
}

func (tx *authTransaction) checkPasted(response rpc.AuthResponse) error {
	tx.mu.Lock()
	advertised := tx.advertised
	tx.mu.Unlock()
	if advertised == nil {
		return invalidNative("the login has no authorization request yet; wait for its challenge")
	}
	query := advertised.Query()
	switch response.Kind {
	case rpc.AuthResponseRedirectURL:
		return checkRedirect(response.Value, query.Get("redirect_uri"), query.Get("state"))
	case rpc.AuthResponseAuthorizationCode:
		return checkCode(response.Value, query.Get("state"))
	}
	return invalidNative("a manualCode login accepts response.kind redirectUrl or authorizationCode")
}

func (tx *authTransaction) claim(expected string) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	switch tx.state {
	case expected:
		tx.state = rpc.AuthStateExchanging
		return nil
	case rpc.AuthStateExpired:
		return nativeFailure(rpc.ErrorExpired, "the login expired; start a new login")
	}
	return invalidNative("the login is " + tx.state + " and accepts no response; start a new login")
}

func (tx *authTransaction) cancelRequest() string {
	tx.mu.Lock()
	if !liveAuthState(tx.state) {
		tx.mu.Unlock()
		return rpc.AuthCancelCompleted
	}
	var note rpc.AuthCompletedNotification
	send := false
	if tx.state != rpc.AuthStateExchanging {
		tx.state = rpc.AuthStateCancelled
		tx.signal()
		note, send = tx.takeCompletionLocked()
	}
	tx.mu.Unlock()
	tx.stop()
	if send {
		tx.emit(note)
	}
	return rpc.AuthCancelCancelled
}

func (tx *authTransaction) prompt() AuthPrompt {
	prompt := AuthPrompt{Open: tx.open, Show: tx.show}
	if tx.flow == rpc.AuthFlowManualCode {
		prompt.Paste = tx.paste
	}
	return prompt
}

func (tx *authTransaction) open(link string) error {
	advertised, err := parseAllowedAuthURL(link)
	if err != nil {
		return fmt.Errorf("parse authorization URL: %w", err)
	}
	challenge := &rpc.AuthChallenge{Kind: tx.flow, AuthorizationURL: link}
	if tx.flow == rpc.AuthFlowManualCode {
		challenge.Prompt = "Paste the redirect URL or the authorization code"
	}
	tx.present(challenge, advertised)
	return nil
}

func (tx *authTransaction) show(code, verification string) {
	if verification != "" {
		if _, err := parseAllowedAuthURL(verification); err != nil {
			tx.failUnsafeChallenge(err)
			return
		}
	}
	tx.present(&rpc.AuthChallenge{Kind: tx.flow, VerificationURL: verification, UserCode: code}, nil)
}

func (tx *authTransaction) failUnsafeChallenge(err error) {
	if tx.work != nil {
		tx.finish(err)
		tx.stop()
		return
	}
	tx.mu.Lock()
	tx.state = rpc.AuthStateFailed
	tx.failure = err.Error()
	tx.challenge = nil
	tx.mu.Unlock()
}

func parseAllowedAuthURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if parsed.Host == "" {
		return nil, errors.New("URL must include a host")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return parsed, nil
	case "http":
		if isLoopbackAuthHost(parsed.Hostname()) {
			return parsed, nil
		}
		return nil, errors.New("non-loopback http URLs are not allowed")
	default:
		return nil, errors.New("URL scheme must be https or loopback http")
	}
}

func isLoopbackAuthHost(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.EqualFold(host, "localhost.localdomain") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func (tx *authTransaction) present(challenge *rpc.AuthChallenge, advertised *url.URL) {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if !liveAuthState(tx.state) {
		return
	}
	tx.challengeEnd = tx.now().Add(tx.window)
	challenge.ExpiresAt = rpc.FormatTimestamp(tx.challengeEnd)
	tx.challenge, tx.advertised, tx.state = challenge, advertised, rpc.AuthStateWaiting
	tx.signal()
}

func (tx *authTransaction) paste(ctx context.Context) (string, error) {
	select {
	case value := <-tx.pasted:
		return value, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (tx *authTransaction) finish(err error) {
	state, failure := tx.outcome(err)
	tx.mu.Lock()
	if err != nil && !liveAuthState(tx.state) {
		tx.mu.Unlock()
		return
	}
	tx.state, tx.failure = state, failure
	tx.signal()
	note, send := tx.takeCompletionLocked()
	tx.mu.Unlock()
	if send {
		tx.emit(note)
	}
}

func (tx *authTransaction) outcome(err error) (string, string) {
	switch {
	case err == nil:
		return rpc.AuthStateSucceeded, ""
	case tx.lapsed(err):
		return rpc.AuthStateExpired, "the login expired before it finished; start a new login"
	case tx.work.Err() != nil:
		return rpc.AuthStateCancelled, ""
	}
	return rpc.AuthStateFailed, err.Error()
}

func (tx *authTransaction) lapsed(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(tx.work.Err(), context.DeadlineExceeded) {
		return true
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.challenge != nil && !tx.now().Before(tx.challengeEnd)
}

func (tx *authTransaction) lapse() {
	tx.mu.Lock()
	if tx.state != rpc.AuthStateAwaitingInput {
		tx.mu.Unlock()
		return
	}
	tx.state = rpc.AuthStateCancelled
	if errors.Is(tx.work.Err(), context.DeadlineExceeded) {
		tx.state = rpc.AuthStateExpired
		tx.failure = "the login expired before it finished; start a new login"
	}
	tx.signal()
	note, send := tx.takeCompletionLocked()
	tx.mu.Unlock()
	if send {
		tx.emit(note)
	}
}

func (tx *authTransaction) takeCompletionLocked() (rpc.AuthCompletedNotification, bool) {
	if tx.notified || liveAuthState(tx.state) || tx.target.Kind != rpc.AuthKindProvider {
		return rpc.AuthCompletedNotification{}, false
	}
	tx.notified = true
	return rpc.AuthCompletedNotification{
		TransactionID: tx.id,
		Target:        tx.target,
		Provider:      tx.target.ID,
		State:         tx.state,
		Success:       tx.state == rpc.AuthStateSucceeded,
		Error:         tx.failure,
	}, true
}

func (tx *authTransaction) signal() {
	if !tx.signalled {
		tx.signalled = true
		close(tx.ready)
	}
}

func (tx *authTransaction) live() bool {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return liveAuthState(tx.state)
}

func (tx *authTransaction) await(ctx context.Context) rpc.AuthStatus {
	select {
	case <-tx.ready:
	case <-ctx.Done():
	}
	return tx.snapshot()
}

func (tx *authTransaction) snapshot() rpc.AuthStatus {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	status := rpc.AuthStatus{TransactionID: tx.id, Target: tx.target, State: tx.state, Error: tx.failure, ExpiresAt: rpc.FormatTimestamp(tx.expires)}
	if tx.challenge != nil && liveAuthState(tx.state) {
		challenge := *tx.challenge
		status.Challenge = &challenge
	}
	return status
}

func providerTargetIDs() []string {
	return slices.Sorted(slices.Values(slices.Concat(auth.Providers(), auth.RunnerServices())))
}

func authProviderMetaOf(id string) authProviderMeta {
	if meta, ok := authProviderCatalog[id]; ok {
		return meta
	}
	if vendor, ok := decide.LookupVendor(id); ok {
		return authProviderMeta{displayName: vendor.Label, order: 20}
	}
	return authProviderMeta{displayName: id, order: 999}
}

func providerGroup(id string, signedIn bool) string {
	if signedIn {
		return rpc.AuthGroupSignedIn
	}
	if slices.Contains(auth.RunnerServices(), id) {
		return rpc.AuthGroupRunners
	}
	return rpc.AuthGroupProviders
}

func authGroupRank(group string) int {
	switch group {
	case rpc.AuthGroupSignedIn:
		return 0
	case rpc.AuthGroupProviders:
		return 1
	case rpc.AuthGroupRunners:
		return 2
	default:
		return 3
	}
}

func compareAuthDescriptors(a, b rpc.AuthDescriptor) int {
	if c := cmp.Compare(authGroupRank(a.Group), authGroupRank(b.Group)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Order, b.Order); c != 0 {
		return c
	}
	return cmp.Compare(a.Target.ID, b.Target.ID)
}

func providerAccount(store *auth.Store, id string) (bool, string, []rpc.AuthSlotSummary) {
	for _, entry := range store.Entries() {
		if entry.ID != id {
			continue
		}
		slots := make([]rpc.AuthSlotSummary, 0, len(entry.Slots))
		for idx, cred := range entry.Slots {
			slots = append(slots, rpc.AuthSlotSummary{
				ID:     id + ":" + cred.IdentityKey(),
				Index:  idx,
				Label:  cred.DisplayLabel(idx),
				Kind:   cred.Type,
				Source: cmp.Or(cred.Source, "stored"),
				Status: "available",
				Active: idx == 0,
			})
		}
		label := cmp.Or(entry.Credential.Email, entry.Credential.AccountID, entry.Credential.Account, entry.Credential.OrgName, entry.Credential.OrgID)
		return len(slots) > 0, label, slots
	}
	if _, native := decide.LookupVendor(id); native {
		_, signedIn := store.EnvCredential(id, "")
		return signedIn, "", nil
	}
	return false, "", nil
}

func parseSlotSelector(p rawAuthTargetParams) (authSlotSelector, error) {
	slotID := strings.TrimSpace(p.SlotID)
	if p.Slot != nil && slotID != "" {
		return authSlotSelector{}, invalidNative("specify at most one of slot or slotId")
	}
	if p.Target.Kind != rpc.AuthKindProvider {
		if p.Slot != nil || slotID != "" {
			return authSlotSelector{}, invalidNative("slot logout applies only to provider targets")
		}
		return authSlotSelector{}, nil
	}
	if p.Slot != nil {
		if *p.Slot < 0 {
			return authSlotSelector{}, invalidNative("slot index must be non-negative")
		}
		return authSlotSelector{hasIndex: true, index: *p.Slot}, nil
	}
	if slotID != "" {
		return authSlotSelector{slotID: slotID}, nil
	}
	return parseTargetNameSlot(strings.TrimSpace(p.Target.Name))
}

func parseTargetNameSlot(name string) (authSlotSelector, error) {
	if name == "" {
		return authSlotSelector{}, nil
	}
	if rawIdx, prefixed := strings.CutPrefix(name, "slot:"); prefixed {
		idx, err := strconv.Atoi(rawIdx)
		if err != nil || idx < 0 {
			return authSlotSelector{}, invalidNative("invalid slot selector " + name)
		}
		return authSlotSelector{hasIndex: true, index: idx}, nil
	}
	if idx, err := strconv.Atoi(name); err == nil {
		if idx < 0 {
			return authSlotSelector{}, invalidNative("slot index must be non-negative")
		}
		return authSlotSelector{hasIndex: true, index: idx}, nil
	}
	return authSlotSelector{slotID: name}, nil
}

func (a *AuthService) logoutProvider(ctx context.Context, host *agent.Host, id string, selector authSlotSelector) error {
	store := host.Auth()
	if store == nil {
		return nativeFailure(rpc.ErrorUnavailable, "the credential store is not available")
	}
	removed, err := removeProviderCredentials(store, id, selector)
	if err != nil {
		return err
	}
	if id == "anthropic" {
		removedSubs := filterClaudeSubCreds(removed)
		if len(removedSubs) > 0 {
			baseDir := claudesubConfigDir(host, store)
			for _, cred := range removedSubs {
				claudesub.RemoveSlotConfigDir(ctx, "", baseDir, cred.IdentityKey(), nil)
			}
			if !hasClaudeSubSlot(ctx, store, id) {
				_ = claudesub.Logout(ctx, "", baseDir, nil)
			}
		}
	}
	return nil
}

func filterClaudeSubCreds(slots []auth.Credential) []auth.Credential {
	var out []auth.Credential
	for _, cred := range slots {
		if isClaudeSubCredential(cred) {
			out = append(out, cred)
		}
	}
	return out
}

func isClaudeSubCredential(c auth.Credential) bool {
	return c.Type == "claudesub" || c.Source == "claudesub"
}

func removeProviderCredentials(store *auth.Store, id string, selector authSlotSelector) ([]auth.Credential, error) {
	if !selector.hasIndex && selector.slotID == "" {
		return store.LogoutCredentials(id)
	}
	var (
		removed auth.Credential
		err     error
	)
	if selector.hasIndex {
		removed, err = store.RemoveSlotAt(id, selector.index)
	} else {
		removed, err = store.RemoveSlotByIdentity(id, selector.slotID)
	}
	if err != nil {
		if errors.Is(err, auth.ErrSlotNotFound) {
			return nil, invalidNative("unknown credential slot for " + id)
		}
		return nil, err
	}
	return []auth.Credential{removed}, nil
}

func checkCallbackMode(flow string, mode jsontext.Value) error {
	required, callback := authCallbackModes[flow]
	if !callback && flow != rpc.AuthFlowAPIKey && flow != rpc.AuthFlowCursorDeepLink {
		return invalidNative("flow must be one of: " + strings.Join(authFlowOrder, ", "))
	}
	if len(mode) == 0 {
		if callback {
			return invalidNative("flow " + flow + " requires callbackMode " + required)
		}
		return nil
	}
	return checkCallbackValue(flow, mode, callback, required)
}

func checkCallbackValue(flow string, mode jsontext.Value, callback bool, required string) error {
	if !callback {
		return invalidNative("flow " + flow + " takes no callbackMode; omit it")
	}
	if mode.Kind() != '"' {
		return invalidNative("callbackMode must be the string " + required + " for flow " + flow)
	}
	var got string
	if err := json.Unmarshal(mode, &got); err != nil || got != required {
		return invalidNative("flow " + flow + " requires callbackMode " + required)
	}
	return nil
}

func checkAuthText(value string, limit int) error {
	policy := textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: limit}}
	if err := textinput.CheckRequest([]textinput.Item{{Field: "response.value", Policy: policy, Text: value}}); err != nil {
		return nativeFailure(rpc.ErrorInvalidParams, err.Error())
	}
	if value == "" {
		return invalidNative("response.value is empty; paste the full value")
	}
	return nil
}

func checkRedirect(value, redirect, state string) error {
	got, err := url.Parse(value)
	want, wantErr := url.Parse(redirect)
	if err != nil || wantErr != nil || got.Scheme != want.Scheme || got.Host != want.Host || got.Path != want.Path {
		return invalidNative("response.value is not the advertised redirect; paste the full address that the browser opened")
	}
	query := got.Query()
	if query.Get("code") == "" {
		return invalidNative("the redirect holds no authorization code; paste the full address that the browser opened")
	}
	if query.Get("state") != state {
		return invalidNative("the redirect state does not match this login; paste the redirect from this login")
	}
	return nil
}

func checkCode(value, state string) error {
	code, pastedState, found := strings.Cut(value, "#")
	if code == "" {
		return invalidNative("the authorization code is empty; paste the code that the provider showed")
	}
	if found && state != "" && pastedState != state {
		return invalidNative("the authorization code state does not match this login; paste the code from this login")
	}
	return nil
}

func liveAuthState(state string) bool {
	return state == rpc.AuthStateAwaitingInput || state == rpc.AuthStateWaiting || state == rpc.AuthStateExchanging
}

func decodeNative[T any](params jsontext.Value) (T, error) {
	var p T
	if len(params) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return p, invalidNative("invalid params: " + err.Error())
	}
	return p, nil
}

func encodeNative(v any) (jsontext.Value, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode authentication result: %w", err)
	}
	return raw, nil
}

func invalidNative(message string) error { return nativeFailure(rpc.ErrorInvalidParams, message) }

func nativeFailure(kind rpc.ErrorKind, message string) error {
	native := rpc.NativeKind(kind)
	return &rpc.RPCError{Code: native.Code, Message: message, Data: native.Data}
}
