package pool

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	DefaultReservePct      = 10
	defaultRateLimitWait   = 30 * time.Second
	defaultOverloadedWait  = 45 * time.Second
	defaultQuotaWait       = 30 * time.Minute
	defaultAuthFailureWait = time.Minute
	refreshLeadMargin      = time.Minute
)

var (
	ErrPostDeltaNoFallback = errors.New("auth pool: cannot rotate credentials after stream delta")
	ErrExhausted           = errors.New("auth pool: all credential slots exhausted")
)

type SlotStatus uint8

const (
	SlotReady SlotStatus = iota
	SlotRateLimited
	SlotQuotaExhausted
	SlotExpired
	SlotReserved
)

func (s SlotStatus) String() string {
	switch s {
	case SlotReady:
		return "ready"
	case SlotRateLimited:
		return "rate-limited"
	case SlotQuotaExhausted:
		return "quota-exhausted"
	case SlotExpired:
		return "expired"
	case SlotReserved:
		return "reserved-for-lead"
	default:
		return "unknown"
	}
}

type Action uint8

const (
	ActionNone Action = iota
	ActionRefreshSame
	ActionRotateSlot
)

type SlotSummary struct {
	Provider string
	SlotID   string
	Label    string
	Status   SlotStatus
	Until    time.Time
	Reason   string
}

type ExhaustedError struct {
	Provider string
	Slots    []SlotSummary
}

func (e *ExhaustedError) Error() string {
	if len(e.Slots) == 0 {
		return fmt.Sprintf("auth pool: no credentials enrolled for %s", e.Provider)
	}
	parts := make([]string, 0, len(e.Slots))
	for _, slot := range e.Slots {
		detail := slot.Status.String()
		if slot.Reason != "" {
			detail += " (" + slot.Reason + ")"
		}
		parts = append(parts, slot.Label+": "+detail)
	}
	return fmt.Sprintf("auth pool: %s slots exhausted: %s", e.Provider, strings.Join(parts, "; "))
}

func (e *ExhaustedError) Unwrap() error { return ErrExhausted }

type Options struct {
	Store          *auth.Store
	Lookup         func(string) (oauth.Provider, bool)
	Refresh        func(context.Context, oauth.Provider, string) (oauth.Token, error)
	Now            func() time.Time
	ReservePct     int
	DisableReserve bool
	RemainingPct   func(provider, slotID string) (int, bool)
}

type Lease struct {
	Provider   string
	SlotIndex  int
	SlotID     string
	Label      string
	Credential auth.Credential
	Bearer     string
}

type ResolveRequest struct {
	SessionID  string
	Provider   string
	APIKeyEnv  string
	Role       string
	ReservePct *int
	Tried      map[string]bool
}

type RecoverRequest struct {
	ResolveRequest
	Current          Lease
	Status           int
	Body             []byte
	Err              error
	RetryAfter       time.Duration
	EmittedDelta     bool
	RefreshedCurrent bool
}

type Recovery struct {
	Lease  Lease
	Action Action
	Notice string
}

type sessionKey struct {
	session     string
	provider    string
	interactive bool
}

type slotState struct {
	status      SlotStatus
	until       time.Time
	reason      string
	fingerprint string
}

type candidate struct {
	index      int
	slotID     string
	label      string
	credential auth.Credential
}

type Pool struct {
	store        *auth.Store
	lookup       func(string) (oauth.Provider, bool)
	refresh      func(context.Context, oauth.Provider, string) (oauth.Token, error)
	now          func() time.Time
	reservePct   int
	remainingPct func(provider, slotID string) (int, bool)

	mu     sync.Mutex
	sticky map[sessionKey]string
	states map[string]slotState
}

func New(opts Options) *Pool {
	lookup := opts.Lookup
	if lookup == nil {
		lookup = oauth.ProviderByID
	}
	refresh := opts.Refresh
	if refresh == nil {
		refresh = oauth.Refresh
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	reservePct := opts.ReservePct
	if opts.DisableReserve {
		reservePct = 0
	} else if reservePct <= 0 {
		reservePct = DefaultReservePct
	}
	return &Pool{
		store:        opts.Store,
		lookup:       lookup,
		refresh:      refresh,
		now:          now,
		reservePct:   reservePct,
		remainingPct: opts.RemainingPct,
		sticky:       make(map[sessionKey]string),
		states:       make(map[string]slotState),
	}
}

func (p *Pool) Resolve(ctx context.Context, req ResolveRequest) (Lease, error) {
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}
	if err := p.store.AdoptExternalChanges(); err != nil {
		return Lease{}, fmt.Errorf("adopt external auth changes: %w", err)
	}
	candidates, err := p.orderedCandidates(ctx, req)
	if err != nil {
		return Lease{}, err
	}
	if len(candidates) == 0 {
		return Lease{}, &ExhaustedError{Provider: req.Provider}
	}
	summaries := make([]SlotSummary, 0, len(candidates))
	for _, item := range candidates {
		lease, summary, ok := p.tryCandidate(ctx, req, item)
		if ok {
			p.pinSticky(req.SessionID, req.Provider, isInteractiveLeadRole(req.Role), lease.SlotID)
			return lease, nil
		}
		summaries = append(summaries, summary)
	}
	return Lease{}, &ExhaustedError{Provider: req.Provider, Slots: summaries}
}

func (p *Pool) EnsureFresh(ctx context.Context, provider string, slot int) (auth.Credential, error) {
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	cred, err := p.loadSlot(ctx, provider, slot)
	if err != nil {
		return auth.Credential{}, err
	}
	if !needsProactiveRefresh(cred, p.now()) {
		return cred, nil
	}
	refreshed, err := p.refreshSlot(ctx, provider, cred.IdentityKey(), "", false)
	if err != nil {
		p.stampRefreshError(candidate{
			index:      slot,
			slotID:     provider + ":" + cred.IdentityKey(),
			label:      cred.DisplayLabel(slot),
			credential: cred,
		}, err, p.now())
		return auth.Credential{}, err
	}
	oldID := provider + ":" + cred.IdentityKey()
	newID := provider + ":" + refreshed.IdentityKey()
	p.clearState(oldID)
	if newID != oldID {
		p.clearState(newID)
	}
	return refreshed, nil
}

func (p *Pool) loadSlot(ctx context.Context, provider string, slot int) (auth.Credential, error) {
	if p.store == nil {
		return auth.Credential{}, errors.New("auth pool: nil store")
	}
	if err := p.store.AdoptExternalChanges(); err != nil {
		return auth.Credential{}, fmt.Errorf("adopt external auth changes: %w", err)
	}
	slots, err := p.store.StoredSlots(ctx, provider)
	if err != nil {
		return auth.Credential{}, err
	}
	if slot < 0 || slot >= len(slots) {
		return auth.Credential{}, fmt.Errorf("%w for %s slot %d", auth.ErrNoCredential, provider, slot)
	}
	return slots[slot], nil
}

func (p *Pool) Recover(ctx context.Context, req RecoverRequest) (Recovery, error) {
	if req.EmittedDelta {
		return Recovery{}, ErrPostDeltaNoFallback
	}
	if err := ctx.Err(); err != nil {
		return Recovery{}, err
	}
	kind := ClassifyFailure(req.Status, req.Body, req.Err)
	if kind == FailureNone {
		return Recovery{}, req.Err
	}
	if kind == FailureAuthRefresh && !req.RefreshedCurrent && canRefreshSlot(req.Current) {
		if refreshed, ok := p.tryStepBRefresh(ctx, req); ok {
			return refreshed, nil
		}
	}
	p.recordFailure(req, kind)
	nextReq := req.ResolveRequest
	nextReq.Tried = cloneTried(req.Tried, req.Current.SlotID)
	lease, err := p.Resolve(ctx, nextReq)
	if err != nil {
		return Recovery{}, err
	}
	notice := fmt.Sprintf("switched %s to %s (%s)", req.Provider, lease.Label, kind.String())
	return Recovery{Lease: lease, Action: ActionRotateSlot, Notice: notice}, nil
}

func (p *Pool) Summaries(ctx context.Context, provider, apiEnv string) ([]SlotSummary, error) {
	if err := p.store.AdoptExternalChanges(); err != nil {
		return nil, fmt.Errorf("adopt external auth changes: %w", err)
	}
	candidates, err := p.orderedCandidates(ctx, ResolveRequest{Provider: provider, APIKeyEnv: apiEnv})
	if err != nil {
		return nil, err
	}
	now := p.now()
	out := make([]SlotSummary, 0, len(candidates))
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, item := range candidates {
		state := p.effectiveStateLocked(item, now)
		out = append(out, SlotSummary{
			Provider: provider,
			SlotID:   item.slotID,
			Label:    item.label,
			Status:   state.status,
			Until:    state.until,
			Reason:   state.reason,
		})
	}
	return out, nil
}

func (p *Pool) orderedCandidates(ctx context.Context, req ResolveRequest) ([]candidate, error) {
	stored, err := p.store.StoredSlots(ctx, req.Provider)
	if err != nil {
		return nil, err
	}
	envCreds := p.store.EnvCredentials(req.Provider, req.APIKeyEnv)
	seen := make(map[string]bool, len(stored)+len(envCreds))
	items := make([]candidate, 0, len(stored)+len(envCreds))
	for idx, envCred := range envCreds {
		id := req.Provider + ":" + envCred.IdentityKey()
		if seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, candidate{
			index:      -1 - idx,
			slotID:     id,
			label:      cmp.Or(req.APIKeyEnv, "env"),
			credential: envCred,
		})
	}
	for index, cred := range stored {
		id := req.Provider + ":" + cred.IdentityKey()
		if seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, candidate{
			index:      index,
			slotID:     id,
			label:      cred.DisplayLabel(index),
			credential: cred,
		})
	}
	return p.prioritizeSticky(req.SessionID, req.Provider, isInteractiveLeadRole(req.Role), items), nil
}

func (p *Pool) prioritizeSticky(sessionID, provider string, interactive bool, items []candidate) []candidate {
	if len(items) < 2 {
		return items
	}
	p.mu.Lock()
	stickyID := p.sticky[sessionKey{session: sessionID, provider: provider, interactive: interactive}]
	p.mu.Unlock()
	if stickyID == "" {
		return items
	}
	for index, item := range items {
		if item.slotID == stickyID && index > 0 {
			ordered := make([]candidate, 0, len(items))
			ordered = append(ordered, item)
			ordered = append(ordered, items[:index]...)
			ordered = append(ordered, items[index+1:]...)
			return ordered
		}
	}
	return items
}

func (p *Pool) tryCandidate(ctx context.Context, req ResolveRequest, item candidate) (Lease, SlotSummary, bool) {
	now := p.now()
	if req.Tried[item.slotID] {
		return Lease{}, p.summaryFor(req.Provider, item, now, "already tried this turn"), false
	}
	if blocked, summary := p.checkBlocked(req.Provider, item, now); blocked {
		return Lease{}, summary, false
	}
	if reserved, summary := p.checkReserve(req, item); reserved {
		return Lease{}, summary, false
	}
	cred := item.credential
	if needsProactiveRefresh(cred, now) && item.index >= 0 {
		refreshed, err := p.refreshSlot(ctx, req.Provider, cred.IdentityKey(), "", false)
		if err != nil {
			p.stampRefreshError(item, err, now)
			return Lease{}, p.summaryFor(req.Provider, item, now, ""), false
		}
		cred = refreshed
	}
	bearer := bearerOf(cred)
	if bearer == "" {
		p.setState(item.slotID, slotState{status: SlotExpired, reason: "empty credential", fingerprint: fingerprint(cred)})
		return Lease{}, SlotSummary{Provider: req.Provider, SlotID: item.slotID, Label: item.label, Status: SlotExpired, Reason: "empty credential"}, false
	}
	return Lease{
		Provider:   req.Provider,
		SlotIndex:  item.index,
		SlotID:     item.slotID,
		Label:      item.label,
		Credential: cred,
		Bearer:     bearer,
	}, SlotSummary{}, true
}

func (p *Pool) checkBlocked(provider string, item candidate, now time.Time) (bool, SlotSummary) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.effectiveStateLocked(item, now)
	if state.status == SlotReady {
		return false, SlotSummary{}
	}
	return true, SlotSummary{
		Provider: provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   state.status,
		Until:    state.until,
		Reason:   state.reason,
	}
}

func isInteractiveLeadRole(role string) bool {
	return role == "" || role == "lead" || role == "default"
}

func (p *Pool) checkReserve(req ResolveRequest, item candidate) (bool, SlotSummary) {
	limit := p.reservePct
	if req.ReservePct != nil {
		limit = *req.ReservePct
	}
	if p.remainingPct == nil || limit <= 0 || isInteractiveLeadRole(req.Role) {
		return false, SlotSummary{}
	}
	remaining, ok := p.remainingPct(req.Provider, item.slotID)
	if !ok || remaining > limit {
		return false, SlotSummary{}
	}
	reason := fmt.Sprintf("%d%% remaining <= %d%% lead reserve", remaining, limit)
	return true, SlotSummary{
		Provider: req.Provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   SlotReserved,
		Reason:   reason,
	}
}

func (p *Pool) tryStepBRefresh(ctx context.Context, req RecoverRequest) (Recovery, bool) {
	refreshed, err := p.refreshSlot(ctx, req.Provider, req.Current.Credential.IdentityKey(), req.Current.Credential.Access, true)
	if err != nil {
		p.stampRefreshError(candidate{
			index:      req.Current.SlotIndex,
			slotID:     req.Current.SlotID,
			label:      req.Current.Label,
			credential: req.Current.Credential,
		}, err, p.now())
		return Recovery{}, false
	}
	bearer := bearerOf(refreshed)
	if bearer == "" || bearer == req.Current.Bearer {
		return Recovery{}, false
	}
	lease := req.Current
	lease.Credential = refreshed
	lease.Bearer = bearer
	p.clearState(lease.SlotID)
	notice := fmt.Sprintf("refreshed %s slot %s", req.Provider, lease.Label)
	return Recovery{Lease: lease, Action: ActionRefreshSame, Notice: notice}, true
}

func (p *Pool) refreshSlot(ctx context.Context, provider, identityKey, rejectedAccess string, forced bool) (auth.Credential, error) {
	def, ok := p.lookup(provider)
	if !ok {
		return auth.Credential{}, fmt.Errorf("no OAuth provider definition for %s", provider)
	}
	return p.store.RefreshSlotUnderLock(ctx, provider, identityKey, func(callCtx context.Context, current auth.Credential) (auth.Credential, bool, error) {
		now := p.now()
		if adopted, ok := adoptAlreadyRefreshed(current, rejectedAccess, forced, now); ok {
			return adopted, false, nil
		}
		if current.Refresh == "" {
			return auth.Credential{}, false, fmt.Errorf("%s token expired and has no refresh token; log in again", provider)
		}
		token, err := p.refresh(callCtx, def, current.Refresh)
		if err != nil {
			return auth.Credential{}, false, err
		}
		return mergeRefreshedCredential(current, token), true, nil
	})
}

func adoptAlreadyRefreshed(current auth.Credential, rejectedAccess string, forced bool, now time.Time) (auth.Credential, bool) {
	if forced {
		if rejectedAccess != "" && current.Access != "" && current.Access != rejectedAccess {
			return current, true
		}
		return auth.Credential{}, false
	}
	if !needsProactiveRefresh(current, now) {
		return current, true
	}
	return auth.Credential{}, false
}

func mergeRefreshedCredential(current auth.Credential, token oauth.Token) auth.Credential {
	updated := current
	updated.Type = "oauth"
	updated.Access = token.Access
	if token.Refresh != "" {
		updated.Refresh = token.Refresh
	}
	if !token.Expires.IsZero() {
		updated.Expires = token.Expires.UTC().Format(time.RFC3339)
	}
	updated.Account = cmp.Or(token.Account, current.Account)
	updated.Email = cmp.Or(token.Email, current.Email)
	updated.OrgID = cmp.Or(token.OrgID, current.OrgID)
	updated.OrgName = cmp.Or(token.OrgName, current.OrgName)
	return updated
}

func (p *Pool) recordFailure(req RecoverRequest, kind FailureKind) {
	now := p.now()
	fp := fingerprint(req.Current.Credential)
	switch kind {
	case FailureRateLimit:
		wait := req.RetryAfter
		if wait <= 0 {
			wait = defaultRateLimitWait
			if req.Status == 529 {
				wait = defaultOverloadedWait
			}
		}
		p.setState(req.Current.SlotID, slotState{status: SlotRateLimited, until: now.Add(wait), reason: fmt.Sprintf("HTTP %d", req.Status), fingerprint: fp})
	case FailureQuota:
		wait := cmp.Or(req.RetryAfter, defaultQuotaWait)
		p.setState(req.Current.SlotID, slotState{status: SlotQuotaExhausted, until: now.Add(wait), reason: "quota exhausted", fingerprint: fp})
	case FailureExpired:
		p.setState(req.Current.SlotID, slotState{status: SlotExpired, reason: "subscription or grant expired", fingerprint: fp})
	case FailureAuthRefresh:
		if !canRefreshSlot(req.Current) {
			p.setState(req.Current.SlotID, slotState{status: SlotExpired, reason: "unauthorized credential", fingerprint: fp})
			return
		}
		p.setState(req.Current.SlotID, slotState{status: SlotRateLimited, until: now.Add(defaultAuthFailureWait), reason: "auth failed after refresh", fingerprint: fp})
	case FailureNone:
	}
}

func (p *Pool) stampRefreshError(item candidate, err error, now time.Time) {
	fp := fingerprint(item.credential)
	if IsDefinitiveRefreshError(err) {
		p.setState(item.slotID, slotState{status: SlotExpired, reason: "refresh grant expired", fingerprint: fp})
		return
	}
	p.setState(item.slotID, slotState{status: SlotRateLimited, until: now.Add(defaultRateLimitWait), reason: "refresh failed transiently", fingerprint: fp})
}

func (p *Pool) summaryFor(provider string, item candidate, now time.Time, fallbackReason string) SlotSummary {
	p.mu.Lock()
	state := p.effectiveStateLocked(item, now)
	p.mu.Unlock()
	reason := cmp.Or(state.reason, fallbackReason)
	return SlotSummary{
		Provider: provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   state.status,
		Until:    state.until,
		Reason:   reason,
	}
}

func (p *Pool) effectiveStateLocked(item candidate, now time.Time) slotState {
	state, ok := p.states[item.slotID]
	if !ok {
		return slotState{status: SlotReady}
	}
	if state.fingerprint != "" && state.fingerprint != fingerprint(item.credential) {
		delete(p.states, item.slotID)
		return slotState{status: SlotReady}
	}
	if state.status != SlotExpired && !state.until.IsZero() && !now.Before(state.until) {
		delete(p.states, item.slotID)
		return slotState{status: SlotReady}
	}
	return state
}

func (p *Pool) setState(slotID string, state slotState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states[slotID] = state
}

func (p *Pool) clearState(slotID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, slotID)
}

func (p *Pool) pinSticky(sessionID, provider string, interactive bool, slotID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sticky[sessionKey{session: sessionID, provider: provider, interactive: interactive}] = slotID
}

func needsProactiveRefresh(cred auth.Credential, now time.Time) bool {
	if cred.Type != "oauth" || cred.Expires == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, cred.Expires)
	if err != nil {
		return false
	}
	return expires.Sub(now) <= refreshLeadMargin
}

func canRefreshSlot(lease Lease) bool {
	return lease.SlotIndex >= 0 && lease.Credential.Type == "oauth" && lease.Credential.Refresh != ""
}

func bearerOf(cred auth.Credential) string {
	if cred.Type == "api_key" {
		return cred.Key
	}
	return cmp.Or(cred.Access, cred.Key)
}

func fingerprint(cred auth.Credential) string {
	sum := sha256.Sum256([]byte(cred.Type + "\x00" + cred.Key + "\x00" + cred.Access + "\x00" + cred.Refresh + "\x00" + cred.Expires))
	return hex.EncodeToString(sum[:8])
}

func cloneTried(tried map[string]bool, add string) map[string]bool {
	next := make(map[string]bool, len(tried)+1)
	maps.Copy(next, tried)
	if add != "" {
		next[add] = true
	}
	return next
}
