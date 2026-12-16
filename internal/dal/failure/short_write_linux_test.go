package failure

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCaptureShortWriteKeepsOnlyCompleteRecords(t *testing.T) {
	const child = "DAL_FAILURE_SHORT_WRITE_CHILD"
	if os.Getenv(child) == "1" {
		checkShortRecordWrite(t)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestCaptureShortWriteKeepsOnlyCompleteRecords$", "-test.timeout=10s")
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("limited capture process: %v: %s", err, out)
	}
}

func TestCaptureRejectsAnUnreadableEviction(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "failures")
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var displace bool
	clock := func() time.Time {
		if displace {
			displace = false
			if err := os.Rename(dir, filepath.Join(home, "kept")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dir, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	store, err := Open(t.Context(), Options{Home: home, Product: "dal", Masker: mapMasker{}, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	input := testInput()
	input.Product, input.ID, input.Time = "dal", strings.Repeat("b", 32), now
	captureRecord(t, store, input)
	writeRawRecord(t, dir, strings.Repeat("c", 32), now.Add(-15*24*time.Hour))
	displace = true
	if _, err := store.Capture(t.Context(), input); !errors.Is(err, unix.ENOTDIR) {
		t.Fatalf("retry with an inaccessible eviction target: got %v, want ENOTDIR", err)
	}
}

func checkShortRecordWrite(t *testing.T) {
	t.Helper()
	var notice strings.Builder
	store := testStore(t, "dalgona", &notice)
	previous := strings.Repeat("1", 32)
	writeRawRecord(t, store.dir, previous, store.now().Add(-15*24*time.Hour))
	before, err := store.Summary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	largeLocal, largePublic := testInput(), testInput()
	largeLocal.Correlation.CallID = strings.Repeat("x", 2048)
	largePublic.Err = errors.New(strings.Repeat("diagnostic ", 300))
	if err = unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: 1536, Max: 1536}); err != nil {
		t.Fatal(err)
	}
	for _, input := range []Input{largeLocal, largePublic} {
		notice.Reset()
		if _, err = store.Capture(t.Context(), input); !errors.Is(err, unix.EFBIG) || !strings.Contains(notice.String(), "details were not written") {
			t.Fatalf("expected a refused capture at the file limit, got %v, %q", err, notice.String())
		}
		after, summaryErr := store.Summary(t.Context())
		if summaryErr != nil || after != before {
			t.Fatalf("short write changed history from %+v to %+v: %v", before, after, summaryErr)
		}
		assertNoStagingLeft(t, store.dir)
	}
}
