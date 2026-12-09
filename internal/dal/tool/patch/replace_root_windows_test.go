//go:build windows

package patch

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestRootPinRenameRetriesHeldFileAndRestoresReadOnlyOnFailure(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "f.txt", "before\n")
	target := filepath.Join(cwd, "f.txt")
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatal(err)
	}
	pin, err := pinRoot(env, "f.txt", target)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.close()

	verifyRootPinRetriesHeldRename(t, pin, cwd, target)
	verifyRootPinRestoresReadOnlyOnFailedRename(t, pin, target)
}

func verifyRootPinRetriesHeldRename(t *testing.T, pin *rootPin, cwd, target string) {
	t.Helper()
	held, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = held.Close()
	}()
	if writeErr := pin.writeFileAt("f.txt.tmp1", []byte("after\n"), 0o400); writeErr != nil {
		t.Fatal(writeErr)
	}
	if renameErr := pin.renameFileAt("f.txt.tmp1", "f.txt"); renameErr != nil {
		t.Fatalf("renameFileAt held file: %v", renameErr)
	}
	if got := readFixture(t, cwd, "f.txt"); got != "after\n" {
		t.Fatalf("f.txt = %q, want after", got)
	}
}

func verifyRootPinRestoresReadOnlyOnFailedRename(t *testing.T, pin *rootPin, target string) {
	t.Helper()
	stillHeld, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stillHeld.Close() }()
	if writeErr := pin.writeFileAt("f.txt.tmp2", []byte("never\n"), 0o400); writeErr != nil {
		t.Fatal(writeErr)
	}
	err = pin.renameFileAt("f.txt.tmp2", "f.txt")
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("renameFileAt past deadline = %v, want access denied or sharing violation", err)
	}
	info, statErr := os.Stat(target)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("read-only target became writable after failed rename: %v", info.Mode().Perm())
	}
}
