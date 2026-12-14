package agent

import (
	"errors"
	"io"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/journal"
)

func TestFailedBatchRetainsOnlyWrittenThreadNames(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run([]string{"prefix", "sync"}[count-1], func(t *testing.T) { checkWrittenNames(t, count) })
	}
}

func checkWrittenNames(t *testing.T, count int) {
	h := newHarness(t)
	thread := h.start()
	ctx := t.Context()
	events := []event.Event{event.ThreadNamed{Name: "first"}, event.ThreadNamed{Name: "second"}}
	result, err := ask(ctx, thread, func(a *actor) appendResult {
		state, raws, prepareErr := a.prepareAppend(events)
		if prepareErr != nil {
			return appendResult{err: prepareErr}
		}
		last, writeErr := h.journal.Append(ctx, thread.ID(), raws[:count]...)
		if writeErr != nil {
			return appendResult{err: writeErr}
		}
		return a.finishAppend(ctx, events, state, raws, appendResult{last, &journal.AppendError{Err: io.ErrShortWrite}})
	})
	if err != nil || !errors.Is(result.err, io.ErrShortWrite) {
		t.Fatalf("write failure lost: %v, %v", err, result.err)
	}
	if got := h.events(thread.ID()); result.head != uint64(len(got)) {
		t.Fatalf("actor head %d, journal head %d", result.head, len(got))
	}
	requireHealthyListedName(t, h.host, thread.ID(), []string{"first", "second"}[count-1])
	if retryErr := thread.SetName(ctx, "retry"); retryErr != nil {
		t.Fatalf("retry: %v", retryErr)
	}
}
