package agent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/journal"
)

func corruptJournal(t *testing.T, h *harness, id string) {
	t.Helper()
	path := filepath.Join(h.home, "sessions", id, "journal.jsonl")
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("agent: read journal: %v", readErr)
	}
	broken := append(slices.Clone(data), []byte("{\"type\":\"user.message\",broken\n")...)
	if writeErr := os.WriteFile(path, broken, 0o600); writeErr != nil {
		t.Fatalf("agent: corrupt journal: %v", writeErr)
	}
}

func findThreadInfo(threads []ThreadInfo, id string) (ThreadInfo, bool) {
	for _, item := range threads {
		if item.ID == id {
			return item, true
		}
	}
	return ThreadInfo{}, false
}

func TestSessionInfoKeepsUndecodableSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	framedID := h.start().ID()
	undecodableID := h.start().ID()
	if _, err := h.journal.Append(t.Context(), undecodableID, []byte(`{"type":"user.message"}`)); err != nil {
		t.Fatalf("agent: append undecodable event: %v", err)
	}
	corruptJournal(t, h, framedID)
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	listed := h.host.AllThreads()
	for _, tc := range []struct {
		name string
		id   string
	}{
		{"framing damage", framedID},
		{"undecodable event", undecodableID},
	} {
		info, ok := findThreadInfo(listed, tc.id)
		if !ok {
			t.Fatalf("agent: %s session %s dropped from AllThreads", tc.name, tc.id)
		}
		if !info.Damaged {
			t.Fatalf("agent: %s session %s not marked damaged: %+v", tc.name, tc.id, info)
		}
	}
}

func TestSessionInfoPropagatesJournalIOError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	id := h.start().ID()
	path := filepath.Join(h.home, "sessions", id, "journal.jsonl")
	h.stopHost(h.host)
	if err := os.Remove(path); err != nil {
		t.Fatalf("agent: remove journal: %v", err)
	}
	h.reopenJournal()
	reopened, err := NewHost(h.cfg)
	if err != nil {
		t.Fatalf("agent: NewHost: %v", err)
	}
	if info, ok := findThreadInfo(reopened.AllThreads(), id); ok {
		t.Fatalf("agent: unreadable session listed as %+v instead of skipped", info)
	}
	_, err = reopened.Resume(t.Context(), id)
	if err == nil {
		t.Fatal("agent: Resume hid missing journal I/O error")
	}
	if _, damaged := errors.AsType[*journal.DamageError](err); damaged {
		t.Fatalf("agent: Resume reported journal I/O error as DamageError: %v", err)
	}
}
