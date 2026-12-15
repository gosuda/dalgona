package agent

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

const maxEmptyRetries = 2

const (
	providerModelsTimeout = 30 * time.Second
	negativeModelsTTL     = time.Minute
)

type catalogIdentity struct{ account string }

type modelCache struct {
	identity catalogIdentity
	models   []model.Model
	expires  time.Time
}

var (
	errEmptyResponse = errors.New("empty model response")
	errOverflowTwice = errors.New("context overflow after compaction")
	errModelsTimeout = errors.New("agent: list provider models timed out")
)

type reply struct {
	itemID     string
	contextSeq uint64
	model      string
	text       strings.Builder
	reasoning  strings.Builder
	calls      []event.ToolCall
	usage      model.Usage
	stop       string
}

type modelFailure struct{ failure model.Error }

func (e modelFailure) Error() string {
	return cmp.Or(e.failure.Message, errorText(e.failure.Err), "model request failed")
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (e modelFailure) overflow() bool {
	return model.Classify(e.failure.Status, e.failure.Body) == model.Overflow
}

func isOverflow(err error) bool {
	failure, ok := errors.AsType[modelFailure](err)
	return ok && failure.overflow()
}

type attemptGuard struct {
	deltas      atomic.Bool
	sideEffects atomic.Bool
}

func (g *attemptGuard) committed() bool {
	return g != nil && (g.deltas.Load() || g.sideEffects.Load())
}

func (g *attemptGuard) hasSideEffects() bool {
	return g != nil && g.sideEffects.Load()
}

func (w *worker) markDelta(text string) {
	if text != "" && w.attempt != nil {
		w.attempt.deltas.Store(true)
	}
}

func (w *worker) markSideEffect() {
	if w.attempt != nil {
		w.attempt.sideEffects.Store(true)
	}
}

func (w *worker) callModel(ctx context.Context, v view, messages []model.Message) (*reply, error) {
	overflowed := false
	for {
		if len(w.triggers) != 0 {
			w.streamRecoveries = streamRecoveryCount(v.contextPath())
		}
		result, err := w.requestWithEmptyRetries(ctx, v, messages)
		if trip, ok := errors.AsType[*ttsrTripError](err); ok {
			v, messages, err = w.handleTTSRTrip(ctx, v, result, trip)
			if err != nil {
				return nil, err
			}
			continue
		}
		if !isOverflow(err) {
			return result, err
		}
		v, messages, err = w.handleModelOverflow(ctx, &overflowed, err)
		if err != nil {
			return nil, err
		}
	}
}

func (w *worker) handleModelOverflow(ctx context.Context, overflowed *bool, cause error) (view, []model.Message, error) {
	if w.attempt.committed() {
		return view{}, nil, cause
	}
	if *overflowed {
		return view{}, nil, errOverflowTwice
	}
	*overflowed = true
	if err := w.recoverOverflow(ctx); err != nil {
		return view{}, nil, err
	}
	return w.context(ctx)
}

func (w *worker) handleTTSRTrip(ctx context.Context, v view, partial *reply, trip *ttsrTripError) (view, []model.Message, error) {
	if partial != nil {
		partial.calls = nil
		partial.stop = ttsrStopReason
		if err := w.journalAssistant(context.WithoutCancel(ctx), partial); err != nil {
			return view{}, nil, err
		}
	}
	eligible := !w.attempt.hasSideEffects() && streamRecoveryCount(v.contextPath()) < 1
	w.t.publish(Update{Kind: UpdateWarning, Thread: w.t.id, Warning: ttsrStatusNotice(trip, eligible)})
	w.t.host.log.Warn("agent: ttsr aborted stream", "thread", w.t.id, "turn", w.turnID, "rule", trip.rule, "recovering", eligible)
	reason, err := w.t.host.mask(trip.Error())
	if err != nil {
		return view{}, nil, err
	}
	if !eligible {
		return view{}, nil, errors.New(reason)
	}
	corrective, err := w.t.host.ttsrCorrectivePrompt(trip)
	if err != nil {
		return view{}, nil, err
	}
	action := event.GuardAction{
		TurnID: w.turnID,
		Kind:   event.GuardActionStreamRecovery,
		Rule:   trip.rule,
		Reason: event.CutText(reason, event.MaxInlineBytes),
	}
	if _, err = w.t.appendEvents(context.WithoutCancel(ctx), action); err != nil {
		return view{}, nil, err
	}
	nextView, nextMessages, err := w.context(ctx)
	if err != nil {
		return view{}, nil, err
	}
	nextMessages = append(nextMessages, model.Message{Role: "user", Text: corrective})
	return nextView, nextMessages, nil
}

func (w *worker) requestWithEmptyRetries(ctx context.Context, v view, messages []model.Message) (*reply, error) {
	for attempt := 0; ; attempt++ {
		req, err := w.request(ctx, v, messages)
		if err != nil {
			return nil, err
		}
		result, err := w.stream(ctx, req, v.head())
		if err != nil || !result.empty() {
			return result, err
		}
		if w.attempt.hasSideEffects() || attempt == maxEmptyRetries {
			return nil, errEmptyResponse
		}
		retry := event.ModelRetry{TurnID: w.turnID, Attempt: attempt + 1, Verdict: "retry"}
		if _, err := w.t.appendEvents(ctx, retry); err != nil {
			return nil, err
		}
	}
}

func (r *reply) empty() bool {
	return strings.TrimSpace(r.text.String()) == "" && len(r.calls) == 0
}

func (w *worker) request(ctx context.Context, v view, messages []model.Message) (model.Request, error) {
	_, modelID, err := model.ParseModelID(w.settings.Model)
	if err != nil {
		return model.Request{}, err
	}
	caps := w.t.host.capabilities(ctx, w.registry, w.settings.Model)
	w.contextWindow = caps.Context
	if !caps.Images {
		if turnHasImages(v, w.turnID) {
			return model.Request{}, errors.New("this model does not accept images")
		}
		messages = withoutImages(messages)
	}
	path := v.contextPath()
	system, tools, err := applyWrapupRequest(path, w.snapshot(v).system(), w.tools.specs)
	if err != nil {
		return model.Request{}, err
	}
	if err = w.resolveTurnEffort(ctx, path, v.records, caps); err != nil {
		return model.Request{}, err
	}
	return model.Request{
		Model: modelID, System: system, Messages: messages, Tools: tools,
		Reasoning: w.turnEffort.Effort, EffortPlan: w.effortPlan(path, caps, messages),
	}, nil
}

func applyWrapupRequest(path []event.Seqd, system string, tools []model.Tool) (string, []model.Tool, error) {
	wrapup, postWrapups := loopWrapupStatus(path)
	if !wrapup {
		return system, tools, nil
	}
	if postWrapups >= 1 {
		return "", nil, errLoopWrapupExhausted
	}
	return system + "\n\n" + loopFinalDirective, nil, nil
}

func ValidateReasoningEffort(requested string, supported []string) error {
	if requested == "" || requested == autoEffort || requested == string(config.ReasoningDefault) || len(supported) == 0 {
		return nil
	}
	if slices.Contains(supported, requested) {
		return nil
	}
	return fmt.Errorf("does not support reasoning effort %s; supported: [%s]", requested, strings.Join(supported, " "))
}

func (w *worker) explicitEffort(effort string, caps model.Model) (string, error) {
	if err := ValidateReasoningEffort(effort, caps.Efforts); err != nil {
		return w.unsupportedEffort(effort, caps, err)
	}
	if slices.Contains(caps.Efforts, effort) {
		return effort, nil
	}
	return "", nil
}

func (w *worker) unsupportedEffort(effort string, caps model.Model, refusal error) (string, error) {
	switch {
	case !w.t.TopLevel():
		return nearestLowerEffort(effort, caps.Efforts), nil
	case w.recovering:
		w.t.host.log.Warn(fmt.Sprintf("reasoning effort %s is not supported by %s; sent without effort", effort, caps.ID))
		return "", nil
	default:
		return "", fmt.Errorf("model %s %w", caps.ID, refusal)
	}
}

func nearestLowerEffort(requested string, declared []string) string {
	want := effortRank(requested)
	nearest, nearestRank := "", -1
	for _, level := range declared {
		if rank := effortRank(level); rank > nearestRank && rank < want {
			nearest, nearestRank = level, rank
		}
	}
	return nearest
}

func effortRank(level string) int {
	switch level {
	case "minimal":
		return 0
	case string(config.ReasoningLow):
		return 1
	case string(config.ReasoningMedium):
		return 2
	case string(config.ReasoningHigh):
		return 3
	case string(config.ReasoningXHigh):
		return 4
	case string(config.ReasoningMax):
		return 5
	}
	return -1
}

func (w *worker) inferredEffort(prompt event.UserMessage, caps model.Model) string {
	for _, notice := range prompt.Notices {
		level := w.t.host.keywordEffort(notice.Word)
		if level == autoEffort {
			return level
		}
		if level != string(config.ReasoningMax) {
			continue
		}
		if slices.Contains(caps.Efforts, string(config.ReasoningMax)) {
			return string(config.ReasoningMax)
		}
	}
	return ""
}

func (w *worker) configuredEffort() string {
	configured := string(w.settings.Effort)
	if w.t.TopLevel() {
		configured = cmp.Or(configured, string(w.activeConfig().Reasoning))
	}
	if configured == string(config.ReasoningDefault) {
		configured = ""
	}
	return configured
}

func turnPrompt(path []event.Seqd, turnID string) event.UserMessage {
	for _, item := range slices.Backward(path) {
		message, ok := item.Event.(event.UserMessage)
		if ok && message.TurnID == turnID && message.Kind == string(InputPrompt) {
			return message
		}
	}
	return event.UserMessage{}
}

func (h *Host) keywordEffort(word string) string {
	for _, keyword := range h.keywords {
		if keyword.Word == word {
			return keyword.Effort
		}
	}
	return ""
}

func (w *worker) stream(ctx context.Context, req model.Request, contextSeq uint64) (*reply, error) {
	provider, _, err := model.ParseModelID(w.settings.Model)
	if err != nil {
		return nil, err
	}
	w.flushInBand(context.WithoutCancel(ctx), contextSeq)
	guard := &attemptGuard{}
	w.attempt = guard
	streamCtx := model.WithRetryWatch(ctx, w.retryWatchFor(guard))
	var served atomic.Value
	streamCtx = w.withFallbackTracking(streamCtx, &served)
	stream, err := w.openStream(streamCtx, provider, req, contextSeq)
	if err != nil {
		return nil, err
	}
	result := &reply{itemID: newID("item-"), contextSeq: contextSeq}
	err = w.consume(ctx, stream, result)
	if closeErr := stream.Close(); closeErr != nil {
		w.t.host.log.Debug("agent: close model stream", "thread", w.t.id, "error", closeErr)
	}
	if chosen, ok := served.Load().(string); ok && chosen != "" && chosen != w.settings.Model {
		result.model = chosen
	}
	w.servedModel = result.model
	return result, err
}

func (w *worker) withFallbackTracking(ctx context.Context, served *atomic.Value) context.Context {
	role := "default"
	if !w.t.TopLevel() {
		role = "subagent"
	}
	return WithFallbackContext(ctx, FallbackContext{
		SessionID: w.conversationID,
		Role:      role,
		Preset:    w.t.effectivePreset(ctx),
		OnNotice: func(msg string) {
			w.t.emitFallbackNotice(role, msg)
		},
		OnServed: func(prov, mod string) {
			if prov != "" && mod != "" {
				served.Store(prov + "/" + mod)
			}
		},
	})
}

func (w *worker) consume(ctx context.Context, stream model.Stream, result *reply) error {
	watchCtx, cancelWatch := context.WithCancelCause(ctx)
	defer cancelWatch(nil)
	watchdog := startSemanticWatchdog(semanticProgressTimeout(ctx), w.inBand, cancelWatch)
	defer watchdog.stop()
	guard := newTTSRGuard()
	guard.triggers = newPhraseMatcher(w.triggers)
	for {
		next, err := stream.Next(watchCtx)
		if errors.Is(context.Cause(watchCtx), errStreamSemanticStall) {
			return errStreamSemanticStall
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if isSemanticProgress(next) {
			watchdog.markProgress()
		}
		if err := w.applyWithTTSR(result, next, guard); err != nil {
			return err
		}
	}
}

func (w *worker) applyWithTTSR(result *reply, next model.Event, guard *ttsrGuard) error {
	switch value := next.(type) {
	case model.TextDelta:
		w.markDelta(value.Text)
		if trip := guard.feedText(value.Text); trip != nil {
			return trip
		}
		if w.streamRecoveries == 0 && !w.attempt.hasSideEffects() {
			if trip := guard.triggers.feed(value.Text); trip != nil {
				return trip
			}
		}
		result.text.WriteString(value.Text)
		w.t.publish(Update{Kind: UpdateTextDelta, ItemID: result.itemID, Delta: value.Text})
		return nil
	case model.ReasoningDelta:
		w.markDelta(value.Text)
		if trip := guard.feedReasoning(value.Text); trip != nil {
			return trip
		}
		result.reasoning.WriteString(value.Text)
		w.t.publish(Update{Kind: UpdateReasoningDelta, ItemID: result.itemID, Delta: value.Text})
		return nil
	default:
		return w.apply(result, next)
	}
}

func (w *worker) apply(result *reply, next model.Event) error {
	switch value := next.(type) {
	case model.TextDelta:
		w.markDelta(value.Text)
		result.text.WriteString(value.Text)
		w.t.publish(Update{Kind: UpdateTextDelta, ItemID: result.itemID, Delta: value.Text})
	case model.ReasoningDelta:
		w.markDelta(value.Text)
		result.reasoning.WriteString(value.Text)
		w.t.publish(Update{Kind: UpdateReasoningDelta, ItemID: result.itemID, Delta: value.Text})
	case model.ToolCall:
		w.markSideEffect()
		args, err := eventArgs(value)
		if err != nil {
			return err
		}
		result.calls = append(result.calls, event.ToolCall{
			ID: cmp.Or(value.ID, newID("call-")), Name: value.Name, Args: args, Freeform: value.Freeform, Resolved: value.Resolved,
			Signature: value.Signature, RedactedThinking: value.RedactedThinking,
		})
	case model.Usage:
		result.usage = value
	case model.Done:
		result.stop = value.StopReason
	case model.Error:
		return modelFailure{failure: value}
	}
	return nil
}

func (w *worker) journalAssistant(ctx context.Context, result *reply) error {
	text, textBlob, err := w.t.host.textPayload(result.text.String())
	if err != nil {
		return err
	}
	reasoning, reasoningBlob, err := w.t.host.textPayload(result.reasoning.String())
	if err != nil {
		return err
	}
	if err = w.storeCallArgs(result.calls); err != nil {
		return err
	}
	calls := result.calls
	if w.inBand != nil {
		pending := make([]event.ToolCall, 0, len(result.calls))
		for _, call := range result.calls {
			if !call.Resolved || !w.inBand.resolved(call.ID) {
				pending = append(pending, call)
			}
		}
		calls = pending
	}
	stop := "stop"
	if len(calls) > 0 {
		stop = "tool_calls"
	}
	message := event.AssistantMessage{
		ItemID: result.itemID, TurnID: w.turnID, Model: result.model, Text: text, TextBlob: textBlob, Reasoning: reasoning, ReasoningBlob: reasoningBlob,
		ToolCalls: calls, StopReason: cmp.Or(result.stop, stop), ContextSeq: result.contextSeq, ContextWindow: w.contextWindow,
		Usage: event.Usage{Input: result.usage.Input, Output: result.usage.Output, CacheRead: result.usage.CacheRead, CacheWrite: result.usage.CacheWrite},
	}
	_, err = w.t.appendEvents(ctx, message)
	return err
}

func (w *worker) storeCallArgs(calls []event.ToolCall) error {
	for i, call := range calls {
		if len(call.Args) == 0 {
			call.Args = jsontext.Value("{}")
		}
		if call.Name == "ask" {
			calls[i].Args = call.Args
			continue
		}
		args, blob, err := w.t.host.rawPayload(call.Args)
		if err != nil {
			return err
		}
		calls[i].Args, calls[i].ArgsBlob = args, blob
	}
	return nil
}

func (h *Host) capabilities(ctx context.Context, registry *model.Registry, id string) model.Model {
	provider, modelID, err := model.ParseModelID(id)
	if err != nil {
		return model.Model{ID: id, Context: model.ContextWindow(id, 0, h.contextOverrides())}
	}
	preset, _ := model.Capabilities(provider, modelID)
	reported := model.Model{ID: modelID, Context: preset.Context}
	listed := false
	for _, item := range h.providerModels(ctx, registry, provider) {
		if item.ID == modelID || item.ID == id {
			reported = item
			listed = true
		}
	}
	if !listed {
		reported.CacheSafeEffort = preset.CacheSafeEffort
		reported.Images = sendsImages(registry, provider)
	}
	if len(reported.Efforts) == 0 {
		reported.Efforts = preset.Efforts
	}
	reported.CacheSafeEffort = reported.CacheSafeEffort && (provider == "openai" || provider == "anthropic")
	reported.Context = model.ContextWindow(id, cmp.Or(reported.Context, preset.Context), h.contextOverrides())
	return reported
}

func (h *Host) providerModels(ctx context.Context, registry *model.Registry, provider string) []model.Model {
	return h.modelsForIdentity(ctx, registry, provider, h.catalogIdentity(ctx, provider))
}

func (h *Host) modelsForIdentity(ctx context.Context, registry *model.Registry, provider string, identity catalogIdentity) []model.Model {
	if models, ok := h.cachedModels(provider, identity); ok {
		return models
	}
	adapter, found := registry.Provider(provider)
	if !found {
		return nil
	}
	key := fmt.Sprintf("%q:%q", provider, identity.account)
	out, err, _ := h.modelsGroup.Do(key, func() (any, error) {
		lookupCtx, cancel := context.WithTimeoutCause(ctx, providerModelsTimeout, errModelsTimeout)
		defer cancel()
		models, err := adapter.Models(lookupCtx)
		if err != nil {
			models = nil
		}
		if !h.storeCatalog(ctx, provider, identity, models) {
			return nil, err
		}
		return models, err
	})
	if err != nil {
		h.log.Warn("agent: list provider models", "provider", provider, "error", err)
	}
	models, _ := out.([]model.Model)
	return models
}

func (h *Host) cachedModels(provider string, identity catalogIdentity) ([]model.Model, bool) {
	h.hostStateMu.Lock()
	cached, ok := h.models[provider]
	h.hostStateMu.Unlock()
	if !ok || cached.identity != identity {
		return nil, false
	}
	if !cached.expires.IsZero() && !h.clock().Before(cached.expires) {
		return nil, false
	}
	return cached.models, true
}

func (h *Host) storeCatalog(ctx context.Context, provider string, identity catalogIdentity, models []model.Model) bool {
	entry := modelCache{identity: identity, models: models}
	if len(models) == 0 {
		entry.expires = h.clock().Add(negativeModelsTTL)
	}
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	if ctx.Err() != nil || h.catalogIdentity(ctx, provider) != identity {
		return false
	}
	h.models[provider] = entry
	return true
}

func (h *Host) contextOverrides() map[string]int {
	models := h.Config().Models
	overrides := make(map[string]int, len(models))
	for id, spec := range models {
		overrides[id] = spec.ContextWindow
	}
	return overrides
}

func (h *Host) ResolveRole(ctx context.Context, role, threadModel string) (string, error) {
	return h.ResolveRoleForThread(ctx, "", role, threadModel)
}
