package fallback

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type State uint8

const (
	StatePreflightSlotSelect State = iota
	StateSameModelProviderFallback
	StateCrossModelChainFallback
	StateStreamingTurn
	StateTerminalExhausted
)

type RevertPolicy string

const (
	RevertCooldownExpiry RevertPolicy = "cooldown-expiry"
	RevertNever          RevertPolicy = "never"
)

type Candidate struct {
	Provider  string
	Model     string
	Wire      string
	APIKeyEnv string
	Efforts   []string
}

func (c Candidate) Selector() string {
	return c.Provider + "/" + c.Model
}

const allowUnlistedProviders = false

var ErrUnlistedProvider = errors.New("fallback: provider is not in allowlist")

func AllowUnlistedProviders() bool {
	return allowUnlistedProviders
}

type fallbackContextKey struct{}

type FallbackContext struct {
	SessionID string
	Role      string
	OnNotice  func(string)
}

func WithFallbackContext(ctx context.Context, fc FallbackContext) context.Context {
	return context.WithValue(ctx, fallbackContextKey{}, fc)
}

func FallbackContextOf(ctx context.Context) FallbackContext {
	v, _ := ctx.Value(fallbackContextKey{}).(FallbackContext)
	return v
}

type Plan struct {
	SessionID           string
	Role                string
	ReservePct          *int
	Primary             Candidate
	SameModelAlternates []Candidate
	FallbackChain       []Candidate
	AllowedProviders    []string
	RevertPolicy        RevertPolicy
}

type StreamOpener func(ctx context.Context, target Candidate, lease pool.Lease, req model.Request) (model.Stream, error)

type Outcome struct {
	ServingProvider string
	ServingModel    string
	SlotLabel       string
	State           State
	IsFallback      bool
}

type CandidateFailure struct {
	Candidate     Candidate
	Summary       string
	Failure       model.Error
	CooldownUntil time.Time
	RetryAfter    time.Duration
	cause         error
}

type ExhaustedError struct {
	Failures         []CandidateFailure
	EarliestProvider string
	EarliestETA      time.Duration
	RecoveryCommand  string
}

func (e *ExhaustedError) Error() string {
	parts := make([]string, 0, len(e.Failures))
	for _, failure := range e.Failures {
		parts = append(parts, failure.Candidate.Selector()+": "+failure.Summary)
	}
	msg := "fallback: all Tier 1 slots and Tier 2 models exhausted: " + strings.Join(parts, "; ")
	if hint := e.recoveryHint(); hint != "" {
		return msg + " (" + hint + ")"
	}
	return msg
}

func (e *ExhaustedError) recoveryHint() string {
	var items []string
	if e.EarliestETA > 0 && e.EarliestProvider != "" {
		items = append(items, "next provider ready: "+e.EarliestProvider+" in "+formatCooldownETA(e.EarliestETA))
	} else if e.EarliestETA > 0 {
		items = append(items, "next retry in "+formatCooldownETA(e.EarliestETA))
	}
	if e.RecoveryCommand != "" {
		items = append(items, "recover: "+e.RecoveryCommand)
	}
	return strings.Join(items, "; ")
}

func (e *ExhaustedError) Unwrap() []error {
	errs := make([]error, 0, len(e.Failures)*2)
	for _, failure := range e.Failures {
		if failure.Failure.Err != nil {
			errs = append(errs, failure.Failure.Err)
		}
		if failure.cause != nil && !errors.Is(failure.Failure.Err, failure.cause) {
			errs = append(errs, failure.cause)
		}
	}
	return errs
}

func (e *ExhaustedError) ModelError() model.Error {
	selected := selectExhaustedFailure(e.Failures)
	selected.Err = e
	selected.Message = e.Error()
	return selected
}

func selectExhaustedFailure(failures []CandidateFailure) model.Error {
	var structured model.Error
	hasStructured := false
	for _, item := range failures {
		failure := item.Failure
		if model.Classify(failure.Status, failure.Body) == model.Overflow {
			return cloneModelError(failure)
		}
		if !hasStructured && (failure.Status != 0 || len(failure.Body) > 0) {
			structured = cloneModelError(failure)
			hasStructured = true
		}
	}
	return structured
}

func cloneModelError(failure model.Error) model.Error {
	failure.Body = slices.Clone(failure.Body)
	return failure
}

type pinKey struct {
	session string
	role    string
}

type Router struct {
	pool             *pool.Pool
	breaker          *FallbackCircuitBreaker
	product          config.Product
	now              func() time.Time
	allowedProviders map[string]bool

	mu     sync.Mutex
	pinned map[pinKey]Candidate
}

type RouterOption func(*Router)

func WithProduct(product config.Product) RouterOption {
	return func(r *Router) {
		r.product = product
	}
}

func WithCircuitBreaker(breaker *FallbackCircuitBreaker) RouterOption {
	return func(r *Router) {
		if breaker != nil {
			r.breaker = breaker
		}
	}
}

func WithClock(now func() time.Time) RouterOption {
	return func(r *Router) {
		if now != nil {
			r.now = now
		}
	}
}

func WithAllowedProviders(providers ...string) RouterOption {
	return func(r *Router) {
		allowed := make(map[string]bool, len(providers))
		for _, provider := range providers {
			if provider != "" {
				allowed[provider] = true
			}
		}
		r.allowedProviders = allowed
	}
}

func NewRouter(credentialPool *pool.Pool, opts ...RouterOption) *Router {
	r := &Router{
		pool:    credentialPool,
		product: config.ProductDal,
		now:     time.Now,
		pinned:  make(map[pinKey]Candidate),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.breaker == nil {
		r.breaker = NewCircuitBreaker(CircuitBreakerConfig{Now: r.now})
	}
	return r
}

func (r *Router) CircuitBreaker() *FallbackCircuitBreaker {
	return r.breaker
}

type Callbacks struct {
	Open               StreamOpener
	Emit               func(model.Event)
	OnNotice           func(string)
	Sleep              func(context.Context, time.Duration) error
	Random             func() float64
	SkipTransientRetry bool
}

type targetExec struct {
	plan    Plan
	req     model.Request
	target  Candidate
	idx     int
	isTier2 bool
	cb      Callbacks
}

type targetResult struct {
	outcome Outcome
	failure CandidateFailure
	done    bool
	err     error
}

func (r *Router) Execute(ctx context.Context, plan Plan, req model.Request, cb Callbacks) (Outcome, error) {
	plan, cb = applyFallbackContext(ctx, plan, cb)
	targets, fallbackIndex := r.buildTargets(plan)
	var failures []CandidateFailure
	for idx, target := range targets {
		res := r.executeTarget(ctx, targetExec{
			plan:    plan,
			req:     req,
			target:  target,
			idx:     idx,
			isTier2: idx >= fallbackIndex,
			cb:      cb,
		})
		if res.done {
			return res.outcome, res.err
		}
		failures = append(failures, res.failure)
	}
	exhausted := buildExhaustedError(failures, r.now(), string(r.product))
	notify(cb.OnNotice, "warning: "+exhausted.Error())
	return Outcome{State: StateTerminalExhausted}, exhausted
}

func applyFallbackContext(ctx context.Context, plan Plan, cb Callbacks) (Plan, Callbacks) {
	fctx := FallbackContextOf(ctx)
	plan.SessionID = cmp.Or(plan.SessionID, fctx.SessionID)
	plan.Role = cmp.Or(plan.Role, fctx.Role)
	if cb.OnNotice == nil {
		cb.OnNotice = fctx.OnNotice
	}
	return plan, cb
}

func (r *Router) executeTarget(ctx context.Context, exec targetExec) targetResult {
	if !r.isProviderAllowed(exec.plan, exec.target.Provider) {
		return unlistedTargetResult(exec.target, exec.cb.OnNotice)
	}
	probe, cbErr := r.breaker.Acquire(exec.target.Provider)
	if cbErr != nil {
		return r.circuitOpenTargetResult(exec.target, cbErr, exec.cb.OnNotice)
	}
	defer probe.Release()
	if exec.idx > 0 {
		notifyHop(exec.cb.OnNotice, exec.target, exec.isTier2)
	}
	adapted := adaptRequest(exec.req, exec.plan.Primary, exec.target)
	res, err := r.runCandidate(ctx, exec.plan, exec.target, adapted, exec.cb)
	if err == nil {
		probe.RecordSuccess()
		res.outcome.IsFallback = exec.target.Selector() != exec.plan.Primary.Selector()
		r.updatePin(exec.plan, exec.target, res.outcome.IsFallback)
		return targetResult{outcome: res.outcome, done: true}
	}
	if res.postDelta || ctx.Err() != nil {
		res.outcome.State = StateTerminalExhausted
		return targetResult{outcome: res.outcome, done: true, err: err}
	}
	return targetResult{failure: r.recordCandidateFailure(exec, probe, res, err)}
}

func (r *Router) isProviderAllowed(plan Plan, provider string) bool {
	if provider == "" {
		return false
	}
	if r.allowedProviders != nil && !r.allowedProviders[provider] {
		return allowUnlistedProviders
	}
	if plan.AllowedProviders != nil && !slices.Contains(plan.AllowedProviders, provider) {
		return allowUnlistedProviders
	}
	return true
}

func unlistedTargetResult(target Candidate, onNotice func(string)) targetResult {
	unlistedErr := fmt.Errorf("%w: %s", ErrUnlistedProvider, target.Provider)
	notify(onNotice, "warning: skipped unlisted provider "+target.Provider+" ("+target.Selector()+")")
	return targetResult{
		failure: CandidateFailure{
			Candidate: target,
			Summary:   unlistedErr.Error(),
			Failure:   model.Error{Err: unlistedErr, Message: unlistedErr.Error()},
			cause:     unlistedErr,
		},
	}
}

func (r *Router) circuitOpenTargetResult(target Candidate, cbErr error, onNotice func(string)) targetResult {
	notify(onNotice, "warning: "+cbErr.Error())
	var retryAfter time.Duration
	var until time.Time
	if openErr, ok := errors.AsType[*CircuitOpenError](cbErr); ok && openErr.RetryAfter > 0 {
		retryAfter = openErr.RetryAfter
		until = r.now().Add(retryAfter)
	}
	return targetResult{
		failure: CandidateFailure{
			Candidate:     target,
			Summary:       cbErr.Error(),
			Failure:       extractModelError(cbErr),
			CooldownUntil: until,
			RetryAfter:    retryAfter,
			cause:         cbErr,
		},
	}
}

func (r *Router) recordCandidateFailure(exec targetExec, probe *ProbeLease, res candidateOutcome, err error) CandidateFailure {
	now := r.now()
	cooldown := failureCooldown(err, res.failure, now)
	if shouldTripBreaker(res.failure, err) {
		if probe.RecordFailure(cooldown) {
			rem := r.breaker.CooldownRemaining(exec.target.Provider)
			notify(exec.cb.OnNotice, "warning: circuit opened for "+exec.target.Provider+" (retry in "+formatCooldownETA(rem)+")")
			if cooldown == 0 {
				cooldown = rem
			}
		}
	} else {
		probe.RecordTransient()
	}
	var until time.Time
	if cooldown > 0 {
		until = now.Add(cooldown)
	}
	return CandidateFailure{
		Candidate:     exec.target,
		Summary:       err.Error(),
		Failure:       res.failure,
		CooldownUntil: until,
		RetryAfter:    cooldown,
		cause:         err,
	}
}

func (r *Router) buildTargets(plan Plan) ([]Candidate, int) {
	if pinned, ok := r.pinnedTarget(plan); ok {
		return buildPinnedTargets(plan, pinned)
	}
	seen := map[string]bool{plan.Primary.Selector(): true}
	targets := appendCandidates([]Candidate{plan.Primary}, plan.SameModelAlternates, seen)
	tier2Start := len(targets)
	targets = appendCandidates(targets, plan.FallbackChain, seen)
	return targets, tier2Start
}

func buildPinnedTargets(plan Plan, pinned Candidate) ([]Candidate, int) {
	seen := map[string]bool{plan.Primary.Selector(): true, pinned.Selector(): true}
	targets := []Candidate{pinned}
	if isSameModelTarget(plan, pinned) {
		targets = appendCandidates(targets, plan.SameModelAlternates, seen)
	}
	tier2Start := len(targets)
	targets = appendCandidates(targets, plan.FallbackChain, seen)
	return targets, tier2Start
}

func isSameModelTarget(plan Plan, candidate Candidate) bool {
	if candidate.Model == plan.Primary.Model {
		return true
	}
	return slices.ContainsFunc(plan.SameModelAlternates, func(alt Candidate) bool {
		return alt.Selector() == candidate.Selector()
	})
}

func appendCandidates(targets, incoming []Candidate, seen map[string]bool) []Candidate {
	for _, item := range incoming {
		if item.Provider == "" || item.Model == "" || seen[item.Selector()] {
			continue
		}
		seen[item.Selector()] = true
		targets = append(targets, item)
	}
	return targets
}

func (r *Router) pinnedTarget(plan Plan) (Candidate, bool) {
	if plan.RevertPolicy != RevertNever || plan.SessionID == "" {
		return Candidate{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	target, ok := r.pinned[pinKey{session: plan.SessionID, role: plan.Role}]
	return target, ok
}

func (r *Router) updatePin(plan Plan, target Candidate, isFallback bool) {
	if plan.RevertPolicy != RevertNever || !isFallback || plan.SessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pinned[pinKey{session: plan.SessionID, role: plan.Role}] = target
}

func adaptRequest(req model.Request, primary, target Candidate) model.Request {
	adapted := req
	adapted.Model = target.Model
	if target.Selector() == primary.Selector() {
		return adapted
	}
	adapted.Messages = model.ProjectMessages(req.Messages, primary.Wire, target.Wire)
	adapted.Reasoning = model.ClampEffort(req.Reasoning, target.Efforts)
	adapted.EffortPlan = model.EffortPlan{}
	return adapted
}

func notify(onNotice func(string), msg string) {
	if onNotice != nil && msg != "" {
		onNotice(msg)
	}
}

func notifyHop(onNotice func(string), target Candidate, isTier2 bool) {
	if isTier2 {
		notify(onNotice, "warning: fallback model "+target.Selector())
		return
	}
	notify(onNotice, "warning: fallback provider "+target.Selector())
}

type attemptResult struct {
	outcome   Outcome
	failure   model.Error
	postDelta bool
}

type candidateOutcome struct {
	outcome   Outcome
	failure   model.Error
	postDelta bool
}

func (r *Router) runCandidate(ctx context.Context, plan Plan, target Candidate, req model.Request, cb Callbacks) (candidateOutcome, error) {
	tried := make(map[string]bool)
	resolveReq := pool.ResolveRequest{
		SessionID:  plan.SessionID,
		Provider:   target.Provider,
		APIKeyEnv:  target.APIKeyEnv,
		Role:       plan.Role,
		ReservePct: plan.ReservePct,
		Tried:      tried,
	}
	lease, err := r.pool.Resolve(ctx, resolveReq)
	if err != nil {
		return candidateOutcome{outcome: Outcome{State: StatePreflightSlotSelect}, failure: extractModelError(err)}, err
	}
	tried[lease.SlotID] = true
	refreshedCurrent := false

	attempts := 0
	for {
		result, err := consumeAttempt(ctx, target, lease, req, cb)
		if err == nil {
			return candidateOutcome{outcome: result.outcome}, nil
		}
		if result.postDelta || ctx.Err() != nil {
			return candidateOutcome{outcome: result.outcome, failure: result.failure, postDelta: true}, err
		}
		nextLease, refreshed, retryErr := r.advanceCandidate(ctx, candidateRecovery{
			resolveReq:       resolveReq,
			lease:            lease,
			refreshedCurrent: refreshedCurrent,
			attempts:         attempts,
			result:           result,
			err:              err,
			cb:               cb,
		})
		if retryErr != nil {
			return candidateOutcome{outcome: Outcome{State: StateSameModelProviderFallback}, failure: result.failure}, retryErr
		}
		if nextLease == nil {
			attempts++
			continue
		}
		lease = *nextLease
		tried[lease.SlotID] = true
		refreshedCurrent = refreshed
	}
}

type candidateRecovery struct {
	resolveReq       pool.ResolveRequest
	lease            pool.Lease
	refreshedCurrent bool
	attempts         int
	result           attemptResult
	err              error
	cb               Callbacks
}

func (r *Router) advanceCandidate(ctx context.Context, cr candidateRecovery) (*pool.Lease, bool, error) {
	recovery, recErr := r.pool.Recover(ctx, pool.RecoverRequest{
		ResolveRequest:   cr.resolveReq,
		Current:          cr.lease,
		Status:           cr.result.failure.Status,
		Body:             cr.result.failure.Body,
		Err:              cr.err,
		RetryAfter:       extractRetryAfter(cr.err, cr.result.failure.Err),
		EmittedDelta:     false,
		RefreshedCurrent: cr.refreshedCurrent,
	})
	if recErr == nil {
		if recovery.Notice != "" {
			notify(cr.cb.OnNotice, "warning: "+recovery.Notice)
		}
		return &recovery.Lease, recovery.Action == pool.ActionRefreshSame, nil
	}
	if retryErr, retried := waitTransientCandidateRetry(ctx, cr.cb, cr.attempts, cr.result, cr.err); retried {
		return nil, cr.refreshedCurrent, retryErr
	}
	return nil, false, recErr
}

func waitTransientCandidateRetry(ctx context.Context, cb Callbacks, attempts int, result attemptResult, err error) (error, bool) {
	if !shouldRetryTransient(cb, attempts, result, err) {
		return nil, false
	}
	delay := model.RetryDelay(attempts, extractRetryAfter(err, result.failure.Err), cb.Random)
	return sleepRetry(ctx, cb.Sleep, delay), true
}

func shouldRetryTransient(cb Callbacks, attempts int, result attemptResult, err error) bool {
	if cb.SkipTransientRetry || attempts >= 3 {
		return false
	}
	if !isTransientRetryError(result.failure.Status, err) {
		return false
	}
	return pool.ClassifyFailure(result.failure.Status, result.failure.Body, err) == pool.FailureNone
}

func isTransientRetryError(status int, err error) bool {
	if status == http.StatusRequestTimeout || (status >= 500 && status <= 599 && status != 529) {
		return true
	}
	if status != 0 {
		return false
	}
	return isTransientTransportErr(err)
}

func isTransientTransportErr(err error) bool {
	for _, target := range []error{model.ErrStreamStartTimeout, model.ErrStreamIdleTimeout, io.ErrUnexpectedEOF, io.ErrClosedPipe} {
		if errors.Is(err, target) {
			return true
		}
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr != nil {
		return true
	}
	_, isSyscall := errors.AsType[*os.SyscallError](err)
	return isSyscall
}

func sleepRetry(ctx context.Context, sleep func(context.Context, time.Duration) error, delay time.Duration) error {
	if sleep != nil {
		return sleep(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func consumeAttempt(ctx context.Context, target Candidate, lease pool.Lease, req model.Request, cb Callbacks) (attemptResult, error) {
	stream, err := cb.Open(ctx, target, lease, req)
	if err != nil {
		return attemptResult{failure: extractModelError(err)}, err
	}
	defer func() { _ = stream.Close() }()
	state := attemptResult{
		outcome: Outcome{
			ServingProvider: target.Provider,
			ServingModel:    target.Model,
			SlotLabel:       lease.Label,
			State:           StateStreamingTurn,
		},
	}
	for {
		event, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			return state, nil
		}
		if nextErr != nil {
			state.failure = extractModelError(nextErr)
			return state, nextErr
		}
		if failure, failed := dispatchStreamEvent(event, &state, cb.Emit); failed {
			state.failure = failure
			return state, cmp.Or(failure.Err, errors.New(failure.Message))
		}
	}
}

func dispatchStreamEvent(event model.Event, state *attemptResult, emit func(model.Event)) (model.Error, bool) {
	if fail, ok := event.(model.Error); ok {
		if state.postDelta {
			emitEvent(emit, fail)
		}
		return fail, true
	}
	applyStreamEvent(event, state)
	emitEvent(emit, event)
	return model.Error{}, false
}

func applyStreamEvent(event model.Event, state *attemptResult) {
	switch e := event.(type) {
	case model.Handoff:
		if e.To != "" {
			state.outcome.ServingModel = e.To
		}
	case model.TextDelta:
		if e.Text != "" {
			state.postDelta = true
		}
	case model.ReasoningDelta:
		if e.Text != "" {
			state.postDelta = true
		}
	case model.ToolCall:
		state.postDelta = true
	}
}

func emitEvent(emit func(model.Event), event model.Event) {
	if emit != nil {
		emit(event)
	}
}

func extractModelError(err error) model.Error {
	if httpErr, ok := errors.AsType[*model.HTTPError](err); ok {
		return model.Error{Err: err, Message: err.Error(), Status: httpErr.Status}
	}
	return model.Error{Err: err, Message: fmt.Sprint(err)}
}

func extractRetryAfter(errs ...error) time.Duration {
	for _, err := range errs {
		if httpErr, ok := errors.AsType[*model.HTTPError](err); ok && httpErr.RetryAfter > 0 {
			return httpErr.RetryAfter
		}
	}
	return 0
}
