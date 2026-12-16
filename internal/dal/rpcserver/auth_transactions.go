package rpcserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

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
