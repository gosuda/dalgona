package agent

import (
	"strings"
	"testing"
)

func TestClearContextCannotDiscardAnArchivedConversation(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.idleThread("preserve-before-archive")
	if err := h.host.Archive(t.Context(), thread.ID()); err != nil {
		t.Fatal(err)
	}
	if !h.host.Archived(thread.ID()) {
		t.Fatal("thread was not archived")
	}
	before := mustRead(t, thread, 0)
	err := thread.ClearContext(t.Context())
	if err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("clear on archived thread: want archive refusal, got %v", err)
	}
	if after := mustRead(t, thread, before.Head); after.Head != before.Head || after.Reset {
		t.Fatalf("refused clear changed head %d to %d, reset=%v", before.Head, after.Head, after.Reset)
	}
	if err := h.host.Unarchive(t.Context(), thread.ID()); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "continue after unarchive")
	h.waitIdle(thread)
	if !strings.Contains(h.model.raw(1), "preserve-before-archive") {
		t.Fatal("refused clear discarded provider history")
	}
}
