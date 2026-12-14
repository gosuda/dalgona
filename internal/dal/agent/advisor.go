package agent

import (
	"context"
	"errors"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func (t *Thread) SetBoundaryHook(hook BoundaryHook) error {
	return askErr(context.Background(), t, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		a.hook = hook
		return nil
	})
}

type deliverResult struct {
	delivery Delivery
	err      error
}

func (t *Thread) Deliver(ctx context.Context, note Note) (Delivery, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, err := ask(ctx, t, func(a *actor) deliverResult { return a.deliver(ctx, note) })
	return result.delivery, errors.Join(err, result.err)
}

func (a *actor) deliver(ctx context.Context, note Note) deliverResult {
	if a.closing {
		return deliverResult{err: ErrClosed}
	}
	if a.damage != nil {
		return deliverResult{err: ErrDamaged}
	}
	if note.ReviewSeq < a.state.ClearedAt {
		return deliverResult{}
	}
	journaled := event.AdvisorNote{
		Advisor: note.Advisor, Severity: note.Severity, Note: note.Text, ReviewSeq: note.ReviewSeq,
		Delivery: string(a.effectiveDelivery(note)),
	}
	if seq, ok := a.state.Notes[event.NoteKey(journaled)]; ok {
		recorded, _ := a.records[seq-1].Event.(event.AdvisorNote)
		return deliverResult{delivery: Delivery(recorded.Delivery)}
	}
	if journaled.Delivery != string(DeliveryContinue) {
		_, err := a.append(ctx, journaled)
		return deliverResult{delivery: Delivery(journaled.Delivery), err: err}
	}
	turnID := newID("turn-")
	if _, err := a.append(ctx, journaled, event.TurnStarted{TurnID: turnID, MailHop: a.lastTurnMailHop()}); err != nil {
		return deliverResult{err: err}
	}
	a.spawnContinuation(turnID)
	return deliverResult{delivery: DeliveryContinue}
}

func (a *actor) effectiveDelivery(note Note) Delivery {
	requested := note.Delivery
	switch {
	case requested == DeliveryAside || !a.autoContinue:
		return DeliveryAside
	case a.busy && a.state.TurnID != "" && note.Severity != "nit":
		return DeliverySteer
	case requested == DeliveryContinue && !a.busy:
		return DeliveryContinue
	default:
		return DeliveryAside
	}
}

func (t *Thread) ReadAfter(seq uint64) (Read, error) {
	return ask(context.Background(), t, func(a *actor) Read { return a.readAfter(seq) })
}

func (a *actor) readAfter(seq uint64) Read {
	out := Read{Head: a.head(), ClearedAt: a.state.ClearedAt}
	for _, item := range a.records[min(seq, a.head()):] {
		switch item.Event.(type) {
		case event.Compaction, event.Branch:
			out.Reset = true
		}
	}
	path := a.view().contextPath()
	if out.Reset {
		out.Events = afterCompactionMarker(path)
		return out
	}
	for _, item := range path {
		if item.Seq > seq {
			out.Events = append(out.Events, item)
		}
	}
	return out
}

func afterCompactionMarker(path []event.Seqd) []event.Seqd {
	for _, item := range slices.Backward(path) {
		marker, ok := item.Event.(event.Compaction)
		if !ok {
			continue
		}
		kept := make([]event.Seqd, 0, len(path))
		for _, it := range path {
			if it.Seq >= marker.FirstKeptSeq {
				kept = append(kept, it)
			}
		}
		return kept
	}
	return path
}
