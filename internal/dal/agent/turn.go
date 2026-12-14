package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

const (
	statusCompleted   = "completed"
	statusInterrupted = "interrupted"
	statusFailed      = "failed"
	hookTimeout       = 30 * time.Second
)

type worker struct {
	t                *Thread
	turnID           string
	turnEffort       event.TurnEffort
	continuation     bool
	registry         *model.Registry
	servedModel      string
	conversationID   string
	inBand           *inBandCalls
	settings         Settings
	tools            *toolset
	contextWindow    int
	turnCtx          context.Context
	round            *reviewRound
	steerBaseline    uint64
	attempt          *attemptGuard
	eligible         bool
	recovering       bool
	reviewed         bool
	reviewFailures   int
	gateAttempts     int
	gatePassed       bool
	requestContext   requestContext
	turnPinned       bool
	turnOverlay      settingsOverlay
	triggers         []prompt.TriggerRule
	streamRecoveries int
}

func pathSettings(created event.SessionCreated, records []event.Seqd) Settings {
	out := Settings{
		Model:     created.Model,
		Approval:  config.Approval(created.Approval),
		Sandbox:   config.SandboxMode(created.Sandbox),
		Effort:    config.Reasoning(created.Effort),
		EditStyle: created.Profile,
	}
	for _, item := range event.ActivePath(records) {
		if message, ok := item.Event.(event.UserMessage); ok {
			out.Model = cmp.Or(message.Model, out.Model)
			out.Approval = cmp.Or(config.Approval(message.Approval), out.Approval)
			out.Sandbox = cmp.Or(config.SandboxMode(message.Sandbox), out.Sandbox)
		}
	}
	return out
}

func (w *worker) activeConfig() config.Config {
	if w.turnPinned {
		return w.turnOverlay.cfg
	}
	return w.t.host.Config()
}

func (w *worker) use(ctx context.Context, v view) error {
	if !w.turnPinned {
		overrides, resetDefault := resolvePathOverrides(v.records)
		w.turnOverlay = settingsOverlay{
			cfg:           w.t.host.Config(),
			authProviders: w.t.host.authenticatedProviders(),
			overrides:     overrides,
			resetDefault:  resetDefault,
		}
		w.conversationID = w.t.providerSession(v.state.ClearedAt)
		w.turnPinned = true
	}
	w.settings = effectiveSettingsWith(w.t.created, v.records, w.turnOverlay)
	style := w.settings.EditStyle
	if w.tools != nil && w.tools.model == w.settings.Model {
		style = w.tools.editStyle
	} else if style == "" {
		style = w.turnOverlay.cfg.EditStyle.EditStyle(w.settings.Model)
	}
	tools, err := w.t.toolsForStyle(ctx, w.settings.Model, style)
	if err != nil {
		return err
	}
	w.tools = tools
	return nil
}

type outcome struct {
	status  string
	failure string
	head    uint64
	final   bool
}

var (
	errYielded     = errors.New("agent: the subagent yielded")
	errHookTimeout = errors.New("agent: a turn_end hook ran past " + hookTimeout.String())
)

func (a *actor) spawn(job func(ctx context.Context)) {
	if a.closing {
		return
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	a.busy, a.cancel = true, cancel
	a.t.workers.Go(func() { job(ctx) })
}

func (a *actor) spawnTurn(turnID string) {
	a.spawn(func(ctx context.Context) { (&worker{t: a.t, turnID: turnID}).runTurn(ctx) })
}

func (a *actor) spawnContinuation(turnID string) {
	a.spawn(func(ctx context.Context) { (&worker{t: a.t, turnID: turnID, continuation: true}).runTurn(ctx) })
}

func (w *worker) release() {
	if err := w.t.do(context.Background(), func(a *actor) { a.idle() }); err != nil {
		w.t.host.log.Debug("agent: release after close", "thread", w.t.id)
	}
}

func (a *actor) idle() {
	if a.cancel != nil {
		a.cancel(nil)
	}
	a.busy, a.cancel = false, nil
}

func (w *worker) runTurn(ctx context.Context) {
	if err := w.containedPrime(ctx); err != nil {
		w.end(ctx, failedOutcome(ctx, err))
		return
	}
	w.drive(ctx)
}

func (w *worker) loadTriggers(v view) {
	cwd := w.t.created.Cwd
	if w.t.created.UntrustedWorkspace {
		cwd = ""
	}
	w.triggers = prompt.TriggerRules(w.t.host.Config().Home, cwd)
	if len(w.triggers) == 0 {
		return
	}
	fired := make(map[string]bool)
	for _, item := range event.ActivePath(v.records) {
		if action, ok := item.Event.(event.GuardAction); ok {
			fired[action.Rule] = true
		}
	}
	w.triggers = slices.DeleteFunc(w.triggers, func(rule prompt.TriggerRule) bool {
		return fired["rule:"+rule.Name]
	})
}

func (w *worker) prime(ctx context.Context) error {
	w.turnCtx = ctx
	if w.requestContext.baseGeneration == 0 {
		if err := w.initializeContext(ctx); err != nil {
			return err
		}
	}
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	if err := w.use(ctx, v); err != nil {
		return err
	}
	w.loadTriggers(v)
	return w.openRegistry()
}

func (w *worker) drive(ctx context.Context) {
	for {
		if w.end(ctx, w.containedLoop(ctx)) {
			return
		}
	}
}

func (w *worker) openRegistry() error {
	registry, err := w.t.host.cfg.Providers(w.onRetry)
	if err != nil {
		return fmt.Errorf("agent: providers: %w", err)
	}
	w.registry = registry
	return nil
}

func (w *worker) onRetry(attempt int, verdict model.Verdict, status int, delay time.Duration) {
	name := "retry"
	if verdict == model.Overflow {
		name = "overflow"
	}
	retry := event.ModelRetry{TurnID: w.turnID, Attempt: attempt, Verdict: name, Status: status, DelayMS: delay.Milliseconds()}
	if _, err := w.t.appendEvents(context.WithoutCancel(w.turnCtx), retry); err != nil {
		w.t.host.log.Warn("agent: journal model.retry", "thread", w.t.id, "error", err)
	}
}

func (w *worker) loop(ctx context.Context) outcome {
	ctx = model.WithRetryWatch(ctx, w.retryWatch())
	waited := false
	for {
		if ctx.Err() != nil {
			return outcome{status: statusInterrupted}
		}
		v, messages, err := w.context(ctx)
		if err != nil {
			return failedOutcome(ctx, err)
		}
		if !needsModel(messages) {
			done, nextWaited, out := w.finishIdleStep(ctx, v, waited)
			if done {
				return out
			}
			waited = nextWaited
			continue
		}
		waited = false
		if done, out := w.runModelStep(ctx, v, messages); done {
			return out
		}
	}
}

func (w *worker) finishIdleStep(ctx context.Context, v view, waited bool) (bool, bool, outcome) {
	if waited {
		return true, true, outcome{status: statusCompleted, head: v.head()}
	}
	closed, gateErr := w.closeReply(ctx, v)
	if gateErr != nil {
		return true, false, failedOutcome(ctx, gateErr)
	}
	return false, closed, outcome{}
}

func (w *worker) runModelStep(ctx context.Context, v view, messages []model.Message) (bool, outcome) {
	err := w.step(ctx, v, messages)
	if errors.Is(err, errYielded) {
		return true, outcome{status: statusCompleted, final: true}
	}
	if err != nil {
		w.captureModelFailure(ctx, err)
		return true, failedOutcome(ctx, err)
	}
	return false, outcome{}
}

func (w *worker) closeReply(ctx context.Context, v view) (bool, error) {
	resume, head := w.turnReview(ctx, v)
	if resume {
		return false, nil
	}
	gateResume, err := w.verifyGate(ctx)
	if err != nil || gateResume {
		return false, err
	}
	w.boundary(ctx, BoundaryAgentEnd, head)
	return true, nil
}

func (w *worker) context(ctx context.Context) (view, []model.Message, error) {
	v, err := w.mailBoundView(ctx)
	if err != nil {
		return v, nil, err
	}
	if err = w.use(ctx, v); err != nil {
		return v, nil, err
	}
	messages, err := w.t.host.projectMessages(v, &w.t.images, &w.t.privateDecisions)
	return v, messages, err
}

func failedOutcome(ctx context.Context, err error) outcome {
	if errors.Is(err, ErrExternalTurnInterrupted) {
		return outcome{status: statusInterrupted}
	}
	if ctx.Err() != nil {
		return outcome{status: statusInterrupted}
	}
	return outcome{status: statusFailed, failure: err.Error()}
}

func (w *worker) consumeInBandCancel(ctx context.Context) {
	if w.inBand != nil && w.inBand.takeCancel() {
		w.interruptTurn(ctx)
	}
}

func (w *worker) step(ctx context.Context, v view, messages []model.Message) error {
	defer w.consumeInBandCancel(ctx)
	w.gatePassed = false
	compacted, err := w.autoCompact(ctx, v)
	if err != nil || compacted {
		return err
	}
	reply, err := w.callModel(ctx, v, messages)
	if err != nil {
		w.flushInBand(context.WithoutCancel(ctx), v.head())
		return err
	}
	if err = w.journalAssistant(ctx, reply); err != nil {
		w.flushInBand(context.WithoutCancel(ctx), v.head())
		return err
	}
	if len(reply.calls) == 0 {
		return w.joinReviews(context.WithoutCancel(ctx))
	}
	w.steerBaseline = reply.contextSeq
	defer func() { w.steerBaseline = 0 }()
	return w.callRound(ctx, reply.calls)
}

func (w *worker) callRound(ctx context.Context, calls []event.ToolCall) error {
	pending, err := w.journalInBand(ctx, calls)
	if err != nil {
		return errors.Join(err, w.joinReviews(context.WithoutCancel(ctx)))
	}
	w.consumeInBandCancel(ctx)
	w.round = &reviewRound{}
	err = w.runCalls(ctx, pending)
	joinErr := w.joinReviews(ctx)
	if err != nil {
		return err
	}
	if joinErr != nil {
		return joinErr
	}
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	if yieldedIn(v, calls) {
		return errYielded
	}
	w.boundary(ctx, BoundaryTurn, v.head())
	return nil
}

func (w *worker) boundary(ctx context.Context, kind BoundaryKind, head uint64) {
	hook, err := ask(context.WithoutCancel(ctx), w.t, func(a *actor) BoundaryHook { return a.hook })
	if err != nil {
		w.t.host.log.Debug("agent: boundary skipped on a closed thread", "thread", w.t.id, "error", err)
		return
	}
	if hook == nil {
		return
	}
	wait := hook(Boundary{Thread: w.t.id, Turn: w.turnID, Kind: kind, Head: head, Continuation: w.continuation})
	if wait == nil {
		return
	}
	if err := wait(ctx); err != nil {
		w.t.host.log.Warn("agent: boundary wait released with an error", "thread", w.t.id, "turn", w.turnID, "error", err)
	}
}

func (w *worker) end(ctx context.Context, o outcome) bool {
	decided, err := ask(context.WithoutCancel(ctx), w.t, func(a *actor) endDecision {
		return endDecision{settle: !a.continues(o), head: a.head()}
	})
	if err != nil {
		w.t.host.log.Warn("agent: turn ended on a closed thread", "thread", w.t.id, "turn", w.turnID, "error", err)
		return true
	}
	if decided.settle {
		w.notifyTurnEnd(ctx, o.status)
	}
	ended, err := ask(context.WithoutCancel(ctx), w.t, func(a *actor) bool {
		if !decided.settle {
			return false
		}
		return a.settleTurn(w.turnID, o, decided.head)
	})
	if err != nil {
		w.t.host.log.Warn("agent: turn ended on a closed thread", "thread", w.t.id, "turn", w.turnID, "error", err)
		return true
	}
	if ended && o.status != statusCompleted {
		w.announceEnd(o.status)
	}
	return ended
}

type endDecision struct {
	settle bool
	head   uint64
}

func (a *actor) settleTurn(turnID string, o outcome, head uint64) bool {
	a.settle(o.status)
	completed := event.TurnCompleted{TurnID: turnID, Status: o.status, Error: o.failure, Operation: a.interruptOperation}
	a.interruptOperation = ""
	if _, err := a.append(context.Background(), completed); err != nil {
		a.t.host.log.Error("agent: journal turn.completed", "thread", a.t.id, "turn", turnID, "error", err)
	}
	a.t.privateDecisions.Clear()
	clear(a.approvals)
	a.cancelQuestions()
	a.idle()
	if !a.closing && o.status == statusCompleted && a.autoContinue && a.newInputSince(head) {
		next := newID("turn-")
		if _, err := a.append(context.Background(), event.TurnStarted{TurnID: next, MailHop: a.turnMailHop(turnID)}); err != nil {
			a.t.host.log.Error("agent: journal turn.started", "thread", a.t.id, "turn", next, "error", err)
		} else {
			a.spawnTurn(next)
		}
		return true
	}
	if !a.closing && o.status == statusCompleted {
		a.mailAutoTurn(context.Background())
	}
	return true
}

func (a *actor) continues(o outcome) bool {
	return !a.closing && o.status == statusCompleted && !o.final && a.newInputSince(o.head)
}

type hookSnapshot struct {
	hook BoundaryHook
	head uint64
}

func (w *worker) announceEnd(status string) {
	snap, err := ask(context.Background(), w.t, func(a *actor) hookSnapshot { return hookSnapshot{hook: a.hook, head: a.head()} })
	if err != nil {
		w.t.host.log.Debug("agent: end boundary skipped on a closed thread", "thread", w.t.id, "error", err)
		return
	}
	if snap.hook == nil {
		return
	}
	if wait := snap.hook(Boundary{Thread: w.t.id, Turn: w.turnID, Kind: BoundaryAgentEnd, Head: snap.head, Ended: status}); wait != nil {
		w.t.host.log.Debug("agent: ignoring a wait for an ended turn", "thread", w.t.id, "turn", w.turnID)
	}
}

func (a *actor) newInputSince(head uint64) bool {
	for _, item := range a.records[min(head, a.head()):] {
		switch value := item.Event.(type) {
		case event.UserMessage:
			return true
		case event.AdvisorNote:
			if value.Delivery != string(DeliveryAside) {
				return true
			}
		}
	}
	return false
}

func (a *actor) settle(status string) {
	reason := interruptedReason
	if status == statusFailed {
		reason = "the turn failed"
	}
	events := make([]event.Event, 0, len(a.state.Approvals)+len(a.state.InFlight)+len(a.state.PendingCalls))
	for _, requestID := range slices.Sorted(maps.Keys(a.state.Approvals)) {
		events = append(events, event.ApprovalResolved{RequestID: requestID, Decision: "cancel", By: "user", Reason: reason})
	}
	interruptedOutput, err := a.t.host.mask("interrupted: " + reason)
	if err != nil {
		a.t.host.log.Error("agent: mask interrupted output", "thread", a.t.id, "error", err)
		interruptedOutput = "[output masking failed]"
	}
	skippedOutput, err := a.t.host.mask("skipped: " + reason)
	if err != nil {
		a.t.host.log.Error("agent: mask skipped output", "thread", a.t.id, "error", err)
		skippedOutput = "[output masking failed]"
	}
	for _, id := range slices.Sorted(maps.Keys(a.state.InFlight)) {
		events = append(events, event.ToolCompleted{CallID: id, Output: interruptedOutput, Recovered: "interrupted"})
	}
	for _, id := range slices.Sorted(maps.Keys(a.state.PendingCalls)) {
		events = append(events, event.ToolCompleted{CallID: id, Output: skippedOutput, Recovered: "skipped"})
	}
	for _, run := range slices.Sorted(maps.Keys(a.state.Scripts)) {
		events = append(events, event.ScriptCompleted{RunID: run, Error: event.CutText("cancelled: "+reason, event.MaxInlineBytes)})
	}
	if _, err := a.append(context.Background(), events...); err != nil {
		a.t.host.log.Error("agent: settle unfinished calls", "thread", a.t.id, "error", err)
	}
}

func (w *worker) notifyTurnEnd(ctx context.Context, status string) {
	hookCtx, cancel := context.WithTimeoutCause(withWorker(context.WithoutCancel(ctx), w), hookTimeout, errHookTimeout)
	defer cancel()
	if err := w.t.ext.TurnEnd(hookCtx, w.turnID, status); err != nil {
		w.t.host.log.Warn("agent: turn_end hook", "thread", w.t.id, "error", err)
	}
}
