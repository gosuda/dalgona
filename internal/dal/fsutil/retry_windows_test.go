//go:build windows

package fsutil

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

func TestRetryRenameExponentialBackoffAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		held := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: windows.ERROR_SHARING_VIOLATION}
		var gaps []time.Duration
		prev := time.Now()
		attempts := 0
		err := RetryRename(func() error {
			attempts++
			now := time.Now()
			if attempts > 1 {
				gaps = append(gaps, now.Sub(prev))
			}
			prev = now
			if attempts <= 8 {
				return held
			}
			return nil
		}, nil)
		if err != nil {
			t.Fatalf("RetryRename = %v, want nil", err)
		}
		want := []time.Duration{
			1 * time.Millisecond,
			2 * time.Millisecond,
			4 * time.Millisecond,
			8 * time.Millisecond,
			16 * time.Millisecond,
			32 * time.Millisecond,
			50 * time.Millisecond,
			50 * time.Millisecond,
		}
		if !slices.Equal(gaps, want) {
			t.Fatalf("backoff gaps = %v, want %v", gaps, want)
		}
	})
}

func checkRetryDeadlineBoundary(t *testing.T, secondEnd, wantFail time.Duration, wantTries int) {
	t.Helper()
	held := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.ERROR_ACCESS_DENIED}
	attempts := 0
	var firstDone time.Time
	err := RetryRename(func() error {
		attempts++
		switch attempts {
		case 1:
			firstDone = time.Now()
		case 2:
			time.Sleep(time.Until(firstDone.Add(secondEnd)))
		}
		return held
	}, nil)
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatalf("RetryRename = %v, want access denied", err)
	}
	if attempts != wantTries {
		t.Fatalf("attempts = %d, want %d", attempts, wantTries)
	}
	if got := time.Since(firstDone); got != wantFail {
		t.Fatalf("failed at %v, want %v", got, wantFail)
	}
}

func TestRetryRenameDeadlineBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		secondEnd time.Duration
		wantFail  time.Duration
		wantTries int
	}{
		{"before deadline clamps final sleep", RenameRetryBudget - time.Millisecond, RenameRetryBudget, 2},
		{"at deadline starts no third attempt", RenameRetryBudget, RenameRetryBudget, 2},
		{"past deadline returns immediately", RenameRetryBudget + 5*time.Millisecond, RenameRetryBudget + 5*time.Millisecond, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkRetryDeadlineBoundary(t, tc.secondEnd, tc.wantFail, tc.wantTries)
			})
		})
	}
}

func TestRetryRenameFastFailsForDirectoryAndNonTransient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		err := RetryRename(func() error {
			attempts++
			return syscall.ERROR_ACCESS_DENIED
		}, func() bool { return true })
		if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) || attempts != 1 {
			t.Fatalf("directory fast-fail attempts=%d err=%v", attempts, err)
		}

		attempts = 0
		err = RetryRename(func() error {
			attempts++
			return os.ErrNotExist
		}, nil)
		if !errors.Is(err, os.ErrNotExist) || attempts != 1 {
			t.Fatalf("non-transient attempts=%d err=%v", attempts, err)
		}
	})
}

func seedReadOnlyTarget(t *testing.T, dir, name, body string) string {
	t.Helper()
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dst, 0o400); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestReplaceFileReadOnly(t *testing.T) {
	dir := t.TempDir()
	dst := seedReadOnlyTarget(t, dir, "ro.txt", "before")
	tmp := filepath.Join(dir, "ro.tmp")
	if err := os.WriteFile(tmp, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(tmp, dst, 0o400); err != nil {
		t.Fatalf("ReplaceFile read-only = %v", err)
	}
	data, readErr := os.ReadFile(dst)
	if readErr != nil || !bytes.Equal(data, []byte("after")) {
		t.Fatalf("dst = %q, %v", data, readErr)
	}
	info, statErr := os.Stat(dst)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("mode = %v, want read-only", info.Mode().Perm())
	}
}

func TestReplaceInRootReadOnly(t *testing.T) {
	dir := t.TempDir()
	seedReadOnlyTarget(t, dir, "ro.txt", "before")
	root, err := OpenRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if writeErr := WriteExclusiveRoot(root, "ro2.tmp", []byte("root-after"), 0o400); writeErr != nil {
		t.Fatal(writeErr)
	}
	if replaceErr := ReplaceInRoot(root, "ro2.tmp", "ro.txt"); replaceErr != nil {
		t.Fatalf("ReplaceInRoot read-only = %v", replaceErr)
	}
	got, readErr := ReadRegularRoot(root, "ro.txt")
	if readErr != nil || string(got) != "root-after" {
		t.Fatalf("ReadRegularRoot = %q, %v", got, readErr)
	}
}
