package journal

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	"testing"

	dalevent "github.com/gosuda/dalgona/internal/dal/agent/event"
)

func hostileThread() []dalevent.Event {
	return []dalevent.Event{
		dalevent.TurnStarted{TurnID: "t0"},
		dalevent.TurnEffort{TurnID: "t0", Effort: "low"},
		dalevent.AssistantMessage{ItemID: "a0", TurnID: "t0", StopReason: "tool_calls", ToolCalls: []dalevent.ToolCall{
			{ID: "c0", Name: "exec", Args: jsontext.Value(`{}`)},
			{ID: "c1", Name: "exec", Args: jsontext.Value(`{}`)},
		}},
		dalevent.ApprovalRequested{RequestID: "r0", CallID: "c0", Summary: "run"},
		dalevent.ApprovalResolved{RequestID: "r0", Decision: "decline", By: "user", Reason: "no\u202e"},
		dalevent.ToolCompleted{CallID: "c0", OK: false, Recovered: "none"},
		dalevent.ToolStarted{CallID: "c1", TurnID: "t0", Tool: "exec", Args: jsontext.Value(`{}`), Class: "exec"},
		dalevent.ToolCompleted{CallID: "c1", OK: true, Recovered: "none"},
		dalevent.TurnCompleted{TurnID: "t0", Status: "completed"},
		dalevent.Compaction{FirstKeptSeq: 10, Method: dalevent.CompactionClear},
		dalevent.TurnStarted{TurnID: "t1"},
		dalevent.AssistantMessage{ItemID: "a1", TurnID: "t1", StopReason: "tool_calls", ToolCalls: []dalevent.ToolCall{
			{ID: "d0", Name: "exec", Args: jsontext.Value(`{}`)},
		}},
		dalevent.ToolStarted{CallID: "d0", TurnID: "t1", Tool: "exec", Args: jsontext.Value(`{}`), Class: "exec"},
	}
}

func writeHostileThread(t *testing.T, dir string) [][]byte {
	t.Helper()
	store := mustOpen(t, dir)
	var raws [][]byte
	for _, e := range hostileThread() {
		raw, err := dalevent.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := store.Append(context.Background(), "s", raws...); err != nil {
		t.Fatal(err)
	}
	closeStore(t, store)
	return raws
}

func copyHostileDir(t *testing.T, from, to string) {
	t.Helper()
	root, err := os.OpenRoot(from)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.CopyFS(to, root.FS()); err != nil {
		t.Fatal(err)
	}
}

func foldReplayed(t *testing.T, label string, got [][]byte) {
	t.Helper()
	state := dalevent.State{}
	for i, raw := range got {
		e, err := dalevent.Decode(raw)
		if err != nil {
			t.Fatalf("%s: replayed record %d does not decode: %v", label, i+1, err)
		}
		if state, err = dalevent.Fold(state, uint64(i+1), e); err != nil {
			t.Fatalf("%s: replayed prefix of %d records does not fold: %v", label, i+1, err)
		}
	}
}

func TestDamagedJournalReplaysOnlyAFoldablePrefixAndStaysReadOnly(t *testing.T) {
	base := t.TempDir()
	want := writeHostileThread(t, base)
	info, err := os.Stat(journalFile(base))
	if err != nil {
		t.Fatal(err)
	}
	size := info.Size()
	for _, dropMirror := range []bool{true, false} {
		for cut := int64(0); cut < size; cut += 13 {
			label := fmt.Sprintf("cut=%d dropMirror=%v", cut, dropMirror)
			dir := t.TempDir()
			copyHostileDir(t, base, dir)
			if err := os.Truncate(journalFile(dir), cut); err != nil {
				t.Fatal(err)
			}
			if dropMirror {
				removeStateDB(t, dir)
			}
			checkReplayPrefix(t, label, dir, want)
		}
	}
}

func TestFlippedByteInJournalNeverReplaysForgedEvents(t *testing.T) {
	base := t.TempDir()
	want := writeHostileThread(t, base)
	original, err := os.ReadFile(journalFile(base))
	if err != nil {
		t.Fatal(err)
	}
	for at := 0; at < len(original); at += 17 {
		label := fmt.Sprintf("flip=%d", at)
		dir := t.TempDir()
		copyHostileDir(t, base, dir)
		damaged := bytes.Clone(original)
		damaged[at] ^= 0x41
		if err := os.WriteFile(journalFile(dir), damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		removeStateDB(t, dir)
		checkReplayPrefix(t, label, dir, want)
	}
}

func checkReplayPrefix(t *testing.T, label, dir string, want [][]byte) {
	t.Helper()
	store, err := Open(dir)
	if err != nil {
		return
	}
	defer store.Close()
	var got [][]byte
	replayErr := store.Replay("s", func(_ uint64, ev []byte) error {
		got = append(got, bytes.Clone(ev))
		return nil
	})
	if len(got) > len(want) {
		t.Fatalf("%s: replay returned %d records, journal held %d", label, len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("%s: replayed record %d is %s, written was %s", label, i+1, got[i], want[i])
		}
	}
	foldReplayed(t, label, got)
	if _, damaged := errors.AsType[*DamageError](replayErr); damaged {
		if _, err := store.Append(context.Background(), "s", event(1)); err == nil {
			t.Fatalf("%s: damaged thread accepted an append", label)
		}
	}
}
