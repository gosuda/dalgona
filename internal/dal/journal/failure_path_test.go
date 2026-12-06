package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	specLineLimit     = 16777216
	specEnvelopeBytes = 181
	specEventFrame    = 24
	specMirrorWait    = 5000 * time.Millisecond
)

func paddedEvent(size int) []byte {
	return []byte(`{"type":"test","pad":"` + strings.Repeat("a", size-specEventFrame) + `"}`)
}

func specLine(seq uint64, prev string, ev []byte) (line []byte, hash string) {
	var seqBE [8]byte
	binary.BigEndian.PutUint64(seqBE[:], seq)
	h := sha256.New()
	_, _ = h.Write([]byte(prev))
	_, _ = h.Write(seqBE[:])
	_, _ = h.Write(ev)
	hash = hex.EncodeToString(h.Sum(nil))
	crc := crc32.Checksum(ev, crc32.MakeTable(crc32.Castagnoli))
	line = fmt.Appendf(nil, `{"seq":%d,"prev":"%s","hash":"%s","crc":"%08x","ev":`, seq, prev, hash, crc)
	line = append(line, ev...)
	return append(line, '}', '\n'), hash
}

func requireHead(t *testing.T, store *Store, want uint64) {
	t.Helper()
	head, err := store.Status("s")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if head.HeadSeq != want || head.Status != SessionOK {
		t.Fatalf("head = %d %s, want %d ok", head.HeadSeq, head.Status, want)
	}
}

func requireFileSize(t *testing.T, path string, want int64) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() != want {
		t.Fatalf("%s holds %d bytes, want %d", filepath.Base(path), info.Size(), want)
	}
}

func requireAppend(t *testing.T, store *Store, want uint64, events ...[]byte) {
	t.Helper()
	seq, err := store.Append(context.Background(), "s", events...)
	if err != nil || seq != want {
		t.Fatalf("Append = %d, %v; want %d, nil", seq, err, want)
	}
}

func requireAppendFails(t *testing.T, store *Store, want uint64, target error, events ...[]byte) {
	t.Helper()
	seq, err := store.Append(context.Background(), "s", events...)
	if err == nil || (target != nil && !errors.Is(err, target)) {
		t.Fatalf("Append error = %v, want a failure that matches %v", err, target)
	}
	if seq != want {
		t.Fatalf("failed Append returned seq %d, want %d", seq, want)
	}
}

func TestAppendKeepsHeadWhenMirrorWriteFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	requireAppend(t, store, 1, event(0))
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	requireAppendFails(t, store, 3, errMirrorClosed, event(1), event(2))
	requireHead(t, store, 3)
	requireAppendFails(t, store, 4, errMirrorClosed, event(3))
	want := [][]byte{event(0), event(1), event(2), event(3)}
	requireEvents(t, replayEvents(t, store, "s"), want)
	_ = store.Close()

	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), want)
	requireHead(t, reopened, 4)
	requireAppend(t, reopened, 5, event(4))
}

func TestReplayReportsMissingJournal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 3)
	closeStore(t, store)

	reopened := mustOpen(t, dir)
	if err := os.Remove(journalFile(dir)); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	calls := 0
	err := reopened.Replay("s", func(uint64, []byte) error {
		calls++
		return nil
	})
	if err == nil || err.Error() != "journal: session s journal missing" {
		t.Fatalf("Replay = %v, want journal: session s journal missing", err)
	}
	if calls != 0 {
		t.Fatalf("Replay delivered %d events from a missing journal", calls)
	}
	if err := reopened.Replay("never-written", func(uint64, []byte) error { return nil }); err != nil {
		t.Fatalf("Replay of a thread with no committed event = %v, want nil", err)
	}
}

func TestAppendRefusesLineOverLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	over := paddedEvent(specLineLimit - specEnvelopeBytes + 1)
	exact := paddedEvent(specLineLimit - specEnvelopeBytes)

	requireAppendFails(t, store, 0, nil, over)
	if _, statErr := os.Stat(journalFile(dir)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused Append left a journal file: %v", statErr)
	}

	requireAppend(t, store, 1, exact)
	requireFileSize(t, journalFile(dir), specLineLimit)

	requireAppendFails(t, store, 1, nil, event(0), over)
	requireFileSize(t, journalFile(dir), specLineLimit)
	requireHead(t, store, 1)
	requireEvents(t, replayEvents(t, store, "s"), [][]byte{exact})

	requireAppend(t, store, 2, event(0))
	closeStore(t, store)
	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), [][]byte{exact, event(0)})
}

func TestOpenRejectsLineOverLimit(t *testing.T) {
	t.Parallel()
	first, firstHash := specLine(1, strings.Repeat("0", 64), event(0))
	cases := []struct {
		name       string
		lineBytes  int
		wantEvents int
		wantHead   uint64
	}{
		{name: "at-limit", lineBytes: specLineLimit, wantEvents: 2, wantHead: 2},
		{name: "one-byte-over", lineBytes: specLineLimit + 1, wantEvents: 1, wantHead: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			second, _ := specLine(2, firstHash, paddedEvent(tc.lineBytes-specEnvelopeBytes))
			if len(second) != tc.lineBytes {
				t.Fatalf("fixture line holds %d bytes, want %d", len(second), tc.lineBytes)
			}
			if err := os.MkdirAll(filepath.Dir(journalFile(dir)), 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			writeFile(t, journalFile(dir), append(bytes.Clone(first), second...))
			store := mustOpen(t, dir)
			if got := replayEvents(t, store, "s"); len(got) != tc.wantEvents {
				t.Fatalf("Replay returned %d events, want %d", len(got), tc.wantEvents)
			}
			requireHead(t, store, tc.wantHead)
			if tc.wantEvents == 2 {
				return
			}
			requireFileSize(t, journalFile(dir), int64(len(first)))
			quarantined := filepath.Join(dir, "quarantine", fmt.Sprintf("s-%d.bin", len(first)))
			requireFileSize(t, quarantined, int64(tc.lineBytes))
		})
	}
}

func holdMirrorGate(t *testing.T, dir string) *os.File {
	t.Helper()
	gate, err := openLockFile(filepath.Join(dir, "state.db.lock"))
	if err != nil {
		t.Fatalf("open state.db.lock: %v", err)
	}
	owned, err := tryLock(gate)
	if err != nil || !owned {
		t.Fatalf("lock state.db.lock = %v, %v", owned, err)
	}
	return gate
}

func TestMirrorLockWaitIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	unlock := mustLockOwnedSession(t, store, "s")
	defer func() { _ = unlock() }()

	gate := holdMirrorGate(t, dir)
	start := time.Now()
	requireAppendFails(t, store, 1, errMirrorBusy, event(0))
	waited := time.Since(start)
	if releaseErr := releaseLock(gate); releaseErr != nil {
		t.Fatalf("release state.db.lock: %v", releaseErr)
	}
	if waited < specMirrorWait || waited >= 2*specMirrorWait {
		t.Fatalf("Append waited %v for state.db.lock, want %v", waited, specMirrorWait)
	}

	gate = holdMirrorGate(t, dir)
	released := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		released <- releaseLock(gate)
	}()
	requireAppend(t, store, 2, event(1))
	if releaseErr := <-released; releaseErr != nil {
		t.Fatalf("release state.db.lock: %v", releaseErr)
	}
	requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(0), event(1)})
}
