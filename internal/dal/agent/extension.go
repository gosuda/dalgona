package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

var ErrNoTurn = errors.New("agent: a nested call ran outside a turn")

type baseExtension struct{}

func (baseExtension) Tools(builtin []tool.Tool) []tool.Tool { return builtin }

func (baseExtension) Visible(specs []tool.Spec) []tool.Spec { return specs }

func (baseExtension) Direct(string) error { return nil }

func (baseExtension) ToolCall(context.Context, tool.Call) (HookVerdict, error) {
	return HookVerdict{}, nil
}

func (baseExtension) TurnEnd(context.Context, string, string) error { return nil }

type ToolResultHook interface {
	ToolResult(ctx context.Context, call tool.Call, completed event.ToolCompleted) error
}

func (w *worker) notifyToolResult(ctx context.Context, p *prepared, completed event.ToolCompleted) {
	hook, ok := w.t.ext.(ToolResultHook)
	if !ok {
		return
	}
	call := tool.Call{ID: p.call.ID, Name: p.call.Name, Args: p.args}
	if err := hook.ToolResult(withWorker(ctx, w), call, completed); err != nil {
		w.t.host.log.Warn("agent: tool_result hook", "thread", w.t.id, "tool", p.call.Name, "error", err)
	}
}

type workerKey struct{}

func withWorker(ctx context.Context, w *worker) context.Context {
	return context.WithValue(ctx, workerKey{}, w)
}

func turnWorker(ctx context.Context) (*worker, error) {
	w, ok := ctx.Value(workerKey{}).(*worker)
	if !ok {
		return nil, ErrNoTurn
	}
	return w, nil
}

func (t *Thread) RecoverNested(ctx context.Context, prefix string) error {
	w, err := turnWorker(ctx)
	if err != nil {
		return err
	}
	v, err := t.view(ctx)
	if err != nil {
		return err
	}
	return w.recoverNested(ctx, v, prefix)
}

func (t *Thread) Records() ([]event.Seqd, event.State, error) {
	v, err := t.view(context.Background())
	return v.records, v.state, err
}

func (t *Thread) Append(ctx context.Context, events ...event.Event) error {
	_, err := t.appendEvents(ctx, events...)
	return err
}

func (t *Thread) StoreRaw(value jsontext.Value) (jsontext.Value, *event.BlobRef, error) {
	return t.host.rawPayload(value)
}

func (t *Thread) LoadRaw(value jsontext.Value, blob *event.BlobRef) (jsontext.Value, error) {
	return t.host.loadRaw(value, blob)
}

func (t *Thread) LoadText(text string, blob *event.BlobRef) (string, error) {
	return t.host.loadText(text, blob)
}

func (t *Thread) MaskBytes(data []byte) ([]byte, error) {
	return t.host.maskBytes(data)
}

func (t *Thread) PutBlob(data []byte) (event.BlobRef, error) {
	sha, err := t.host.journal.PutBlob(data)
	if err != nil {
		return event.BlobRef{}, fmt.Errorf("agent: store blob: %w", err)
	}
	return event.BlobRef{Blob: sha, Bytes: int64(len(data))}, nil
}

func (t *Thread) Blob(ref event.BlobRef) ([]byte, error) {
	return t.host.Blob(&ref)
}

func (t *Thread) RunNestedCall(ctx context.Context, call event.ToolCall) error {
	w, err := turnWorker(ctx)
	if err != nil {
		return err
	}
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	pending := approvalFor(v, call.ID)
	if pending.resolved {
		pending.requestID = ""
	}
	evidence := snapshot.Evidence{Consumer: snapshot.ConsumerEvaluator, Cutoff: v.head()}
	return w.runNestedCall(ctx, call, pending.requestID, evidence)
}

func (w *worker) runNestedCall(ctx context.Context, call event.ToolCall, requestID string, evidence snapshot.Evidence) error {
	item, ok := w.tools.lookup(call.Name)
	if !ok {
		return w.declineCall(ctx, call, requestID, decline("mode:"+string(w.settings.Approval), "Tool "+call.Name+" not found"))
	}
	p, err := w.admit(ctx, &prepared{call: call, tool: item, class: item.Class(), args: call.Args, evidence: evidence}, requestID)
	if err != nil || p == nil {
		return err
	}
	completed, err := w.execute(ctx, p)
	if err != nil {
		return err
	}
	head, err := w.t.appendEvents(ctx, completed)
	if err == nil {
		for _, ref := range deliveredRefs(completed.Output) {
			if _, restored := w.t.restoredRefs[ref]; !restored {
				w.t.snapshots.Bind(ref, evidence.Consumer, head)
			}
		}
		w.startReview(w.turnCtx, p, completed)
	}
	return err
}

func (t *Thread) StartChild(ctx context.Context, callID string, req TaskRequest) (string, error) {
	if t.created.Parent != "" {
		return "", errNestedSpawn
	}
	if err := validateTaskRequest(req); err != nil {
		return "", err
	}
	id, err := t.childID(ctx, callID)
	if err != nil {
		return "", err
	}
	slots := t.slots()
	if err = slots.take(ctx, id); err != nil {
		return "", err
	}
	child, err := t.launchChild(ctx, callID, id, req)
	if err != nil {
		slots.give(id)
		return "", err
	}
	t.host.slots.releaseWhenIdle(slots, child)
	return child.id, nil
}

func (t *Thread) launchChild(ctx context.Context, callID, id string, req TaskRequest) (*Thread, error) {
	if err := validateTaskRequest(req); err != nil {
		return nil, err
	}
	child, err := t.childFor(ctx, callID, id, req)
	if err != nil {
		return nil, err
	}
	report, err := ask(ctx, child, func(a *actor) childReport { return a.childReport() })
	if err != nil {
		return nil, err
	}
	if report.stage == stageNeedsPrompt {
		err = child.Submit(ctx, Input{Kind: InputPrompt, Text: req.Prompt})
		if err != nil && ctx.Err() != nil {
			t.StopChild(child.id)
		}
	}
	return child, err
}

func (t *Thread) ChildText(ctx context.Context, childID string) (string, error) {
	text, _, err := t.ChildOutput(ctx, childID)
	return text, err
}

func (t *Thread) ChildOutput(ctx context.Context, childID string) (string, bool, error) {
	child, err := t.host.Resume(ctx, childID)
	if err != nil {
		return "", false, err
	}
	return finalText(ctx, child)
}

func (t *Thread) StopChild(childID string) {
	child, err := t.host.Resume(context.Background(), childID)
	if err != nil {
		return
	}
	child.Interrupt()
	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		running, askErr := ask(drainCtx, child, func(a *actor) bool {
			return a.busy || a.state.TurnID != ""
		})
		if askErr != nil || !running {
			return
		}
		if err := waitTurnEnd(drainCtx, child); err != nil {
			return
		}
	}
}

type childEnd struct {
	running bool
	history childHistory
	err     error
}

func (a *actor) childEnd() childEnd {
	if a.damage != nil {
		return childEnd{err: a.damage}
	}
	if a.busy || a.state.TurnID != "" {
		return childEnd{running: true}
	}
	history := scanChild(a.records)
	switch history.turn.Status {
	case statusFailed:
		return childEnd{err: fmt.Errorf("agent: child turn failed: %s", history.turn.Error)}
	case statusInterrupted:
		return childEnd{err: errInterrupted}
	default:
		return childEnd{history: history}
	}
}

func finalText(ctx context.Context, child *Thread) (string, bool, error) {
	for {
		end, err := ask(ctx, child, (*actor).childEnd)
		switch {
		case err != nil:
			return "", false, err
		case end.err != nil:
			return "", false, end.err
		case end.running:
			err = waitTurnEnd(ctx, child)
		case end.history.yield != nil:
			return string(child.yieldResult(*end.history.yield).Output), true, nil
		default:
			text, loadErr := child.host.loadText(end.history.last.Text, end.history.last.TextBlob)
			return text, false, loadErr
		}
		if err != nil {
			return "", false, err
		}
	}
}
