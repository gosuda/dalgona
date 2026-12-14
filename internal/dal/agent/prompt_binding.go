package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

const maxMemoryInjectionTokens = 15000

func (a *actor) establishBase(ctx context.Context) error {
	if a.state.CurrentBaseGeneration != 0 {
		return nil
	}
	base, err := a.t.host.mask(a.t.system)
	if err != nil {
		return err
	}
	window := a.t.host.promptWindow(a.t.host.effectiveSettings(a.t.created, a.records, a.t.host.Config()).Model)
	if len(base)/4 >= window-compactReserve(window) {
		return errors.New("agent: system prompt exceeds context window")
	}
	_, err = a.append(ctx, event.PromptBase{Generation: 1, Content: base})
	return err
}

func (a *actor) bindContext(ctx context.Context, turnID string) (requestContext, error) {
	if err := a.establishBase(ctx); err != nil {
		return requestContext{}, err
	}
	if turnID == "" {
		return a.currentContext(), nil
	}
	bound, ok := a.state.PromptBindings[turnID]
	if !ok {
		bound = event.PromptBound{TurnID: turnID, BaseGeneration: a.state.CurrentBaseGeneration, MemoryGeneration: a.state.CurrentMemoryGeneration}
		if _, err := a.append(ctx, bound); err != nil {
			return requestContext{}, err
		}
	}
	return newRequestContext(a.state, bound, a.head())
}

func (a *actor) acceptMemory(ctx context.Context, read memoryRead) {
	if errors.Is(read.err, errMemoryBusy) {
		return
	}
	defer a.t.host.refreshes.serve(a.t.id, read.requested)
	if read.err != nil {
		a.memoryNotice(read.err.Error())
		return
	}
	if read.absent {
		return
	}
	a.applyMemoryContent(ctx, read.content)
}

func (a *actor) applyMemoryContent(ctx context.Context, raw string) {
	content, err := a.t.host.mask(raw)
	if err != nil {
		a.memoryNotice(err.Error())
		return
	}
	content = strings.TrimSpace(content)
	suffix := prompt.MemorySuffix(content)
	if !utf8.ValidString(content) || len(suffix) > event.MaxMemoryBytes || (len(suffix)+3)/4 > maxMemoryInjectionTokens {
		a.memoryNotice("memory: source exceeds injection bounds")
		return
	}
	if content == a.currentMemory() {
		return
	}
	generation := a.state.CurrentMemoryGeneration + 1
	if _, err := a.append(ctx, event.MemoryUpdated{Generation: generation, Content: content}); err != nil {
		a.memoryNotice(err.Error())
		return
	}
	a.memoryNotice("cache miss: memory changed")
}

func (a *actor) memoryNotice(text string) {
	a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: a.t.host.maskedText(text)})
}

func (w *worker) initializeContext(ctx context.Context) error {
	limit := w.t.host.memoryReadLimit()
	if !w.recovering && !w.continuation && limit > 0 && w.t.host.refreshes.due(w.t.id) {
		read := w.readMemory(ctx, limit)
		if err := askErr(ctx, w.t, func(a *actor) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.acceptMemory(ctx, read)
			return nil
		}); err != nil {
			return err
		}
	}
	type result struct {
		context requestContext
		err     error
	}
	bound, err := ask(ctx, w.t, func(a *actor) result {
		value, failure := a.bindContext(ctx, w.turnID)
		return result{context: value, err: failure}
	})
	if err != nil || bound.err != nil {
		return fmt.Errorf("agent: bind prompt: %w", errors.Join(err, bound.err))
	}
	w.requestContext = bound.context
	w.requestContext.memoryEnabled = limit > 0
	return nil
}
