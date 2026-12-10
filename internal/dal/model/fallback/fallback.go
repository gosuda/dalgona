package fallback

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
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

type Plan struct {
	SessionID           string
	Role                string
	ReservePct          *int
	Primary             Candidate
	SameModelAlternates []Candidate
	FallbackChain       []Candidate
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
	Candidate Candidate
	Summary   string
}

type ExhaustedError struct {
	Failures []CandidateFailure
}

func (e *ExhaustedError) Error() string {
	parts := make([]string, 0, len(e.Failures))
	for _, failure := range e.Failures {
		parts = append(parts, failure.Candidate.Selector()+": "+failure.Summary)
	}
	return "fallback: all Tier 1 slots and Tier 2 models exhausted: " + strings.Join(parts, "; ")
}

type pinKey struct {
	session string
	role    string
}

type Router struct {
	pool *pool.Pool

	mu     sync.Mutex
	pinned map[pinKey]Candidate
}

func NewRouter(credentialPool *pool.Pool) *Router {
	return &Router{
		pool:   credentialPool,
		pinned: make(map[pinKey]Candidate),
	}
}

type Callbacks struct {
	Open     StreamOpener
	Emit     func(model.Event)
	OnNotice func(string)
}

func (r *Router) Execute(ctx context.Context, plan Plan, req model.Request, cb Callbacks) (Outcome, error) {
	targets, fallbackIndex := r.buildTargets(plan)
	var failures []CandidateFailure
	for idx, target := range targets {
		isTier2 := idx >= fallbackIndex
		adapted := adaptRequest(req, plan.Primary, target)
		if idx > 0 {
			notifyHop(cb.OnNotice, target, isTier2)
		}
		outcome, postDelta, err := r.runCandidate(ctx, plan, target, adapted, cb)
		if err == nil {
			outcome.IsFallback = target.Selector() != plan.Primary.Selector()
			r.updatePin(plan, target, outcome.IsFallback)
			return outcome, nil
		}
		if postDelta || ctx.Err() != nil {
			outcome.State = StateTerminalExhausted
			return outcome, err
		}
		failures = append(failures, CandidateFailure{Candidate: target, Summary: err.Error()})
	}
	return Outcome{State: StateTerminalExhausted}, &ExhaustedError{Failures: failures}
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
	if pinned.Model == plan.Primary.Model {
		targets = appendCandidates(targets, plan.SameModelAlternates, seen)
	}
	tier2Start := len(targets)
	targets = appendCandidates(targets, plan.FallbackChain, seen)
	return targets, tier2Start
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
	if len(target.Efforts) > 0 {
		adapted.Reasoning = model.ClampEffort(req.Reasoning, target.Efforts)
	}
	return adapted
}

func notifyHop(onNotice func(string), target Candidate, isTier2 bool) {
	if onNotice == nil {
		return
	}
	if isTier2 {
		onNotice("fallback model " + target.Selector())
		return
	}
	onNotice("fallback provider " + target.Selector())
}

type attemptResult struct {
	outcome   Outcome
	failure   model.Error
	postDelta bool
}

func (r *Router) runCandidate(ctx context.Context, plan Plan, target Candidate, req model.Request, cb Callbacks) (Outcome, bool, error) {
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
		return Outcome{State: StatePreflightSlotSelect}, false, err
	}
	tried[lease.SlotID] = true
	refreshedCurrent := false

	for {
		result, err := consumeAttempt(ctx, target, lease, req, cb)
		if err == nil {
			return result.outcome, false, nil
		}
		if result.postDelta || ctx.Err() != nil {
			return result.outcome, true, err
		}
		recovery, recErr := r.pool.Recover(ctx, pool.RecoverRequest{
			ResolveRequest:   resolveReq,
			Current:          lease,
			Status:           result.failure.Status,
			Body:             result.failure.Body,
			Err:              err,
			RetryAfter:       extractRetryAfter(err, result.failure.Err),
			EmittedDelta:     false,
			RefreshedCurrent: refreshedCurrent,
		})
		if recErr != nil {
			return Outcome{State: StateSameModelProviderFallback}, false, recErr
		}
		if cb.OnNotice != nil && recovery.Notice != "" {
			cb.OnNotice(recovery.Notice)
		}
		lease = recovery.Lease
		tried[lease.SlotID] = true
		refreshedCurrent = recovery.Action == pool.ActionRefreshSame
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
