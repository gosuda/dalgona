package journal

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSharedAppendCannotRepairItsOwnPartialWriteOnRetry(t *testing.T) {
	const child = "JOURNAL_FILE_LIMIT_CHILD"
	if os.Getenv(child) == "1" {
		for _, delta := range []int{-1, 0, 1} {
			checkLimitedAppend(t, delta)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSharedAppendCannotRepairItsOwnPartialWriteOnRetry$", "-test.timeout=5s")
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("limited writer: %v: %s", err, out)
	}
}

func checkLimitedAppend(t *testing.T, delta int) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenShared(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, s)
	release, err := s.LockSession("s")
	if err != nil {
		t.Fatal(err)
	}
	defer mustRelease(t, release)
	first := []byte(`{"type":"test","body":"` + strings.Repeat("x", 48<<10) + `"}`)
	line, _ := specLine(1, strings.Repeat("0", 64), first)
	seq, err := appendWithFileLimit(t, s, first, len(line)+delta)
	if _, ok := errors.AsType[*AppendError](err); !ok || !errors.Is(err, unix.EFBIG) {
		t.Fatalf("delta %d: missing file size failure: %v", delta, err)
	}
	want := uint64(1)
	if delta < 0 {
		want = 0
	}
	if seq != want {
		t.Fatalf("delta %d: verified head %d, want %d", delta, seq, want)
	}
	checkLimitedRetry(t, s, delta, first)
}

func appendWithFileLimit(t *testing.T, s *Store, first []byte, limit int) (uint64, error) {
	t.Helper()
	if limit <= 0 {
		return 0, errors.New("invalid journal boundary")
	}
	var original unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &original); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: uint64(limit), Max: original.Max}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &original); err != nil {
			t.Fatal(err)
		}
	}()
	return s.Append(t.Context(), "s", first, event(2))
}

func checkLimitedRetry(t *testing.T, s *Store, delta int, first []byte) {
	t.Helper()
	seq, err := s.Append(t.Context(), "s", event(3))
	if delta == 0 {
		if err != nil || seq != 2 {
			t.Fatalf("complete first line blocked retry: %d, %v", seq, err)
		}
		requireEvents(t, replayEvents(t, s, "s"), [][]byte{first, event(3)})
		return
	}
	if err == nil {
		t.Fatalf("delta %d: retry accepted over partial record at head %d", delta, seq)
	}
	requireLimitedDamage(t, s, delta, seq, first)
}

func requireLimitedDamage(t *testing.T, s *Store, delta int, seq uint64, first []byte) {
	t.Helper()
	var prefix [][]byte
	err := s.Replay("s", func(_ uint64, raw []byte) error {
		prefix = append(prefix, bytes.Clone(raw))
		return nil
	})
	damage, ok := errors.AsType[*DamageError](err)
	if !ok || damage.Seq != seq+1 || damage.Session != "s" {
		t.Fatalf("delta %d: missing damage after head %d: %v", delta, seq, err)
	}
	if delta < 0 && len(prefix) != 0 {
		t.Fatal("incomplete first record replayed")
	}
	if delta > 0 {
		requireEvents(t, prefix, [][]byte{first})
	}
}
