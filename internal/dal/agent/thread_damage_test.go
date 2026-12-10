package agent

import (
	"context"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func requireNoThreadName(t *testing.T, events []event.Seqd, forbidden string) {
	t.Helper()
	for _, rec := range events {
		if named, ok := rec.Event.(event.ThreadNamed); ok && named.Name == forbidden {
			t.Fatalf("agent: forbidden thread name %q persisted in journal", forbidden)
		}
	}
}

func requireHealthyListedName(t *testing.T, host *Host, id, want string) {
	t.Helper()
	for _, item := range host.Threads() {
		if item.ID == id && item.Name == want && !item.Damaged {
			return
		}
	}
	t.Fatalf("agent: thread %s missing healthy name %q in Host.Threads: %+v", id, want, host.Threads())
}

func TestCleanJournalFailureKeepsThreadUsable(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(text("still healthy"))
	thread := h.start()
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.Canceled)
	if err := thread.SetName(ctx, "cancelled"); err == nil {
		t.Fatal("agent: cancelled SetName returned no error")
	}
	requireNoThreadName(t, h.events(thread.ID()), "cancelled")
	if err := thread.SetName(t.Context(), "recovered"); err != nil {
		t.Fatalf("agent: healthy SetName after clean failure: %v", err)
	}
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if last := lastTurn(h.events(thread.ID())); last.Status != statusCompleted {
		t.Fatalf("agent: follow-up turn status = %+v, want completed", last)
	}
	requireHealthyListedName(t, h.host, thread.ID(), "recovered")
}
