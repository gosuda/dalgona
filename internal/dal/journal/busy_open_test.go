package journal

import (
	"crypto/sha256"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/cockroachdb/pebble/v2"
)

func mirrorContents(t *testing.T, path string) map[string][sha256.Size]byte {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	contents := make(map[string][sha256.Size]byte)
	for _, entry := range entries {
		if entry.Type().IsRegular() && entry.Name() != "LOCK" {
			contents[entry.Name()] = sha256.Sum256(readFile(t, filepath.Join(path, entry.Name())))
		}
	}
	return contents
}

func requireHomeOwned(t *testing.T, dir string, err error) {
	t.Helper()
	if owned, ok := errors.AsType[*homeOwnedError](err); !ok || owned.home != dir || err.Error() != "another dalgona process owns "+dir {
		t.Errorf("missing home ownership refusal: %v", err)
	}
}

func TestOpenSharedDoesNotQuarantineBusyMirror(t *testing.T) {
	dir := t.TempDir()
	owner := mustOpen(t, dir)
	appendEvents(t, owner, "active", 1)
	path := filepath.Join(dir, "state.db")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	contents := mirrorContents(t, path)
	second, err := OpenShared(dir)
	if err == nil {
		closeStore(t, second)
		t.Fatal("opened a busy mirror")
	}
	requireHomeOwned(t, dir, err)
	if !errors.Is(err, errMirrorBusy) {
		t.Errorf("lost mirror lock error: %v", err)
	}
	if entries, readErr := os.ReadDir(owner.quarantineDir()); readErr != nil || len(entries) != 0 {
		t.Errorf("busy mirror quarantined: %v, %v", entries, readErr)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("busy state.db moved or replaced: %v", err)
	}
	if !maps.Equal(contents, mirrorContents(t, path)) {
		t.Fatal("busy state.db contents changed")
	}
}

func TestOpenDoesNotQuarantineInaccessibleMirror(t *testing.T) {
	dir := t.TempDir()
	closeStore(t, mustOpen(t, dir))
	marker := filepath.Join(dir, "state.db", "original")
	writeFile(t, marker, []byte("intact"))
	prev := openMirrorHook
	t.Cleanup(func() { openMirrorHook = prev })
	openMirrorHook = func(string, *pebble.Lock) (*pebble.DB, error) {
		return nil, os.ErrPermission
	}
	if _, err := Open(dir); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("open error = %v, want permission denied", err)
	}
	if got := string(readFile(t, marker)); got != "intact" {
		t.Fatalf("inaccessible mirror replaced: marker = %q", got)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "quarantine")); err != nil || len(entries) != 0 {
		t.Fatalf("inaccessible mirror quarantined: %v, %v", entries, err)
	}
}
