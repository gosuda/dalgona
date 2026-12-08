package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

func countMirrorOpens(t *testing.T) *atomic.Int64 {
	t.Helper()
	prev := openMirrorHook
	var count atomic.Int64
	openMirrorHook = func(path string, lock *pebble.Lock) (*pebble.DB, error) {
		count.Add(1)
		return prev(path, lock)
	}
	t.Cleanup(func() { openMirrorHook = prev })
	return &count
}

func makeSessionDir(t *testing.T, name string) string {
	t.Helper()
	sdir := filepath.Join(t.TempDir(), "sessions", name)
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	return sdir
}

func mustHoldRepairLock(t *testing.T, sdir string) func() error {
	t.Helper()
	release, err := holdLock(filepath.Join(sdir, "repair.lock"))
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func mustHoldRepairGate(t *testing.T, sdir string) func() error {
	t.Helper()
	release, err := holdRepairGate(sdir)
	if err != nil {
		t.Fatalf("holdRepairGate: %v", err)
	}
	return release
}

func requireBoundedWait(t *testing.T, waited time.Duration, what string) {
	t.Helper()
	if waited < repairGateWait || waited >= 2*repairGateWait {
		t.Fatalf("%s waited %v, want [%v, %v)", what, waited, repairGateWait, 2*repairGateWait)
	}
}

func assertRepairGateBusy(t *testing.T, sdir string) {
	t.Helper()
	probe, err := openLockFile(filepath.Join(sdir, "repair.lock"))
	if err != nil {
		t.Fatalf("open probe repair.lock: %v", err)
	}
	owned, err := tryLock(probe)
	_ = probe.Close()
	if err != nil || owned {
		t.Fatalf("repair.lock probe = %v, %v; want held", owned, err)
	}
}

func TestHoldRepairGateReleasesLock(t *testing.T) {
	t.Parallel()
	sdir := makeSessionDir(t, "g")
	release := mustHoldRepairGate(t, sdir)
	assertRepairGateBusy(t, sdir)
	mustRelease(t, release)
	mustRelease(t, release)
	mustRelease(t, mustHoldRepairGate(t, sdir))
}

func TestHoldRepairGateCapsWaitAt5000ms(t *testing.T) {
	t.Parallel()
	sdir := makeSessionDir(t, "g")
	gateRelease := mustHoldRepairLock(t, sdir)
	start := time.Now()
	release, err := holdRepairGate(sdir)
	waited := time.Since(start)
	if release != nil || !errors.Is(err, errRepairGateBusy) {
		_ = gateRelease()
		t.Fatalf("holdRepairGate = %v, %v; want nil, %v", release != nil, err, errRepairGateBusy)
	}
	mustRelease(t, gateRelease)
	requireBoundedWait(t, waited, "holdRepairGate")
	mustRelease(t, mustHoldRepairGate(t, sdir))
}

func TestHoldRepairGateReleasesAfterTransientContention(t *testing.T) {
	t.Parallel()
	sdir := makeSessionDir(t, "g")
	gateRelease := mustHoldRepairLock(t, sdir)
	released := make(chan error, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		released <- gateRelease()
	}()
	release := mustHoldRepairGate(t, sdir)
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	mustRelease(t, release)
}

func TestSessionUnlockTimeoutWaitAndRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	appendEvents(t, store, "g", 1)
	sdir, err := sessionDirFor(dir, "g")
	if err != nil {
		t.Fatal(err)
	}
	release := mustLockOwnedSession(t, store, "g")
	gateRelease := mustHoldRepairLock(t, sdir)
	start := time.Now()
	unlockErr := release()
	waited := time.Since(start)
	mustRelease(t, gateRelease)
	if !errors.Is(unlockErr, errRepairGateBusy) {
		t.Fatalf("release error = %v, want %v", unlockErr, errRepairGateBusy)
	}
	requireBoundedWait(t, waited, "release")
	if !store.sessionLockedByUs(sdir) {
		t.Fatal("timed out release dropped ownership")
	}
	mustRelease(t, release)
	if store.sessionLockedByUs(sdir) {
		t.Fatal("release left session marked owned")
	}
	mustRelease(t, mustLockSession(t, dir, "g"))
}

func TestSessionUnlockConcurrent(t *testing.T) {
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	sdir, err := sessionDirFor(dir, "g")
	if err != nil {
		t.Fatal(err)
	}
	release := mustLockOwnedSession(t, store, "g")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = release() })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatalf("concurrent release: %v", err)
	}
	if store.sessionLockedByUs(sdir) {
		t.Fatal("concurrent release left ownership set")
	}
}

func TestSessionUnlockReleaseErrorForgetsOwnership(t *testing.T) {
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	sdir, err := sessionDirFor(dir, "g")
	if err != nil {
		t.Fatal(err)
	}
	file, err := lockSessionFile(sdir, "g")
	if err != nil {
		t.Fatal(err)
	}
	store.noteSessionLocked(sdir)
	release := store.sessionUnlock(sdir, file)
	if cerr := file.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	if uerr := release(); uerr == nil {
		t.Fatal("release with closed lock file succeeded")
	}
	if store.sessionLockedByUs(sdir) {
		t.Fatal("failed file release leaked store ownership")
	}
	mustRelease(t, mustLockSession(t, dir, "g"))
}

func seedSearchableSessions(t *testing.T, dir string, count, perSession int) {
	t.Helper()
	store := mustOpen(t, dir)
	for i := range count {
		id := fmt.Sprintf("s-%02d", i)
		events := make([][]byte, 0, perSession)
		for n := range perSession {
			if n == 0 {
				events = append(events, searchUser("needle item in "+id))
			} else {
				events = append(events, event(n))
			}
		}
		if _, err := store.Append(context.Background(), id, events...); err != nil {
			t.Fatalf("Append %s: %v", id, err)
		}
	}
	closeStore(t, store)
}

func assertReplaysMatch(t *testing.T, store *Store, count, wantEvents int) {
	t.Helper()
	for i := range count {
		id := fmt.Sprintf("s-%02d", i)
		if got := replayEvents(t, store, id); len(got) != wantEvents {
			t.Fatalf("%s replayed %d events, want %d", id, len(got), wantEvents)
		}
	}
}

func TestOpenSharedMinimalMirrorOpens(t *testing.T) {
	dir := t.TempDir()
	seedSearchableSessions(t, dir, 10, 5)
	opens := countMirrorOpens(t)

	shared := mustOpenShared(t, dir)
	if got := opens.Load(); got != 1 {
		t.Fatalf("OpenShared opened Pebble %d times, want 1", got)
	}
	opens.Store(0)
	assertReplaysMatch(t, shared, 10, 5)
	if got := opens.Load(); got != 0 {
		t.Fatalf("Replay after OpenShared opened Pebble %d times, want 0", got)
	}
	hits, err := shared.Search(context.Background(), SearchQuery{Text: "needle"})
	if err != nil || len(hits) != 10 {
		t.Fatalf("Search = %d hits, err = %v; want 10, nil", len(hits), err)
	}
	if got := opens.Load(); got != 1 {
		t.Fatalf("Search opened Pebble %d times, want 1", got)
	}
	release := mustLockOwnedSession(t, shared, "s-00")
	if seq, err := shared.Append(context.Background(), "s-00", event(99)); err != nil || seq != 6 {
		t.Fatalf("Append seq = %d, err = %v", seq, err)
	}
	mustRelease(t, release)
	if got := opens.Load(); got != 2 {
		t.Fatalf("Search + Append opened Pebble %d times, want 2", got)
	}
}

func corruptMirrorSessionHash(t *testing.T, dir, sid string, seq uint64) string {
	t.Helper()
	raw := openRawMirror(t, dir)
	wantHash, err := corruptMirrorHash(raw, sid, seq)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if cerr := raw.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	return wantHash
}

func TestOpenSharedRepairsDirtySessionsWithoutReopeningCleanOnes(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	for i := range 6 {
		appendEvents(t, store, fmt.Sprintf("s-%d", i), 3)
	}
	closeStore(t, store)

	wantHash := corruptMirrorSessionHash(t, dir, "s-2", 2)
	tornPath := filepath.Join(dir, "sessions", "s-4", "journal.jsonl")
	committed := readFile(t, tornPath)
	writeFile(t, tornPath, append(bytes.Clone(committed), `{"seq":4,"prev":"`...))

	opens := countMirrorOpens(t)
	shared := mustOpenShared(t, dir)
	if got := opens.Load(); got > 4 {
		t.Fatalf("OpenShared opened Pebble %d times, want <= 4", got)
	}
	got, err := fetchRow(shared.mirror, "s-2", 2)
	if err != nil || !got.ok || got.hash != wantHash {
		t.Fatalf("repaired mirror row = %+v, %v; want %s", got, err, wantHash)
	}
	for i := range 6 {
		requireEvents(t, replayEvents(t, shared, fmt.Sprintf("s-%d", i)), numberedEvents(3))
	}
	if !bytes.Equal(readFile(t, tornPath), committed) {
		t.Fatal("torn tail on s-4 was not truncated")
	}
}

func TestOpenSharedConcurrentReadsWritesAndOpens(t *testing.T) {
	dir := t.TempDir()
	seed := mustOpenShared(t, dir)
	for i := range 4 {
		id := fmt.Sprintf("c-%d", i)
		release := mustLockOwnedSession(t, seed, id)
		appendEvents(t, seed, id, 3)
		mustRelease(t, release)
	}
	closeStore(t, seed)

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for g := range 4 {
		wg.Go(func() {
			s, err := OpenShared(dir)
			if err != nil {
				errs <- err
				return
			}
			defer func() { errs <- s.Close() }()
			sid := fmt.Sprintf("c-%d", g)
			rel, err := s.LockSession(sid)
			if err == nil {
				_, aerr := s.Append(context.Background(), sid, event(10+g))
				errs <- errors.Join(aerr, rel())
			}
			_, serr := s.Sessions()
			errs <- serr
			_ = s.Replay("c-0", func(uint64, []byte) error { return nil })
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	exclusive := mustOpen(t, dir)
	for i := range 4 {
		got := replayEvents(t, exclusive, fmt.Sprintf("c-%d", i))
		if len(got) < 3 {
			t.Fatalf("c-%d replayed %d events, want >= 3", i, len(got))
		}
	}
	closeStore(t, exclusive)
	requireNoMirrorQuarantine(t, dir)
}

func gateFirstMirrorOpen(t *testing.T) (<-chan struct{}, chan<- struct{}) {
	t.Helper()
	prev := openMirrorHook
	var armed atomic.Bool
	armed.Store(true)
	inside := make(chan struct{})
	proceed := make(chan struct{})
	openMirrorHook = func(p string, lock *pebble.Lock) (*pebble.DB, error) {
		if armed.CompareAndSwap(true, false) {
			close(inside)
			<-proceed
		}
		return prev(p, lock)
	}
	t.Cleanup(func() { openMirrorHook = prev })
	return inside, proceed
}

func awaitTwoErrors(t *testing.T, first, second <-chan error, labelA, labelB string) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for range 2 {
		select {
		case err := <-first:
			if err != nil {
				t.Fatalf("%s: %v", labelA, err)
			}
		case err := <-second:
			if err != nil {
				t.Fatalf("%s: %v", labelB, err)
			}
		case <-timeout:
			t.Fatalf("deadlock waiting for %s and %s", labelA, labelB)
		}
	}
}

func TestLoadSessionConcurrentWithStatusNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s-a", 3)
	appendEvents(t, store, "s-b", 3)
	closeStore(t, store)

	shared := mustOpenShared(t, dir)
	path := filepath.Join(dir, "sessions", "s-a", "journal.jsonl")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	inside, proceed := gateFirstMirrorOpen(t)
	replayDone := make(chan error, 1)
	go func() {
		replayDone <- shared.Replay("s-a", func(uint64, []byte) error { return nil })
	}()
	<-inside
	statusDone := make(chan error, 1)
	go func() {
		_, err := shared.Status("s-b")
		statusDone <- err
	}()
	time.Sleep(200 * time.Millisecond)
	close(proceed)
	awaitTwoErrors(t, replayDone, statusDone, "Replay", "Status")
}

func TestStoreAppendInsideSynctestBubble(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	t.Cleanup(func() { closeStore(t, store) })

	synctest.Test(t, func(t *testing.T) {
		if _, err := store.Append(context.Background(), "s-bubble", event(1)); err != nil {
			t.Fatalf("Append inside synctest bubble: %v", err)
		}
	})
}
