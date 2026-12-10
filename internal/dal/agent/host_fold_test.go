package agent

import (
	"testing"
)

func TestThreadInfoPersistsNameAcrossReopen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	if err := thread.SetName(t.Context(), "listed"); err != nil {
		t.Fatalf("agent: set name: %v", err)
	}
	id := thread.ID()
	findListed := func(host *Host) ThreadInfo {
		t.Helper()
		for _, item := range host.Threads() {
			if item.ID == id {
				return item
			}
		}
		t.Fatalf("agent: thread %s missing from Host.Threads", id)
		return ThreadInfo{}
	}
	live := findListed(h.host)
	if live.Name != "listed" || live.Archived {
		t.Fatalf("live ThreadInfo = %+v, want Name=listed Archived=false", live)
	}
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	reopened := findListed(h.host)
	if reopened.Name != "listed" || reopened.Archived {
		t.Fatalf("reopened ThreadInfo = %+v, want Name=listed Archived=false", reopened)
	}
}
