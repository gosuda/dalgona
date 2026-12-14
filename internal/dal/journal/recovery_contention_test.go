package journal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupRecoveryDoesNotReplaceBusyCandidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writeFile(t, path, []byte("garbage"))
	for _, name := range []string{"state.db.bak", "state.db.bak.old"} {
		backup := filepath.Join(dir, name)
		if err := os.Mkdir(backup, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(backup, "CURRENT"), []byte(name))
	}
	gate := holdMirrorGate(t, dir)
	t.Cleanup(func() {
		if err := releaseLock(gate); err != nil {
			t.Fatal(err)
		}
	})
	_, err := Open(dir)
	requireHomeOwned(t, dir, err)
	if !errors.Is(err, errMirrorBusy) {
		t.Errorf("lost mirror lock error: %v", err)
	}
	requireUntouchedMirrorCandidates(t, dir)
}

func requireUntouchedMirrorCandidates(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "state.db")
	if got := string(readFile(t, path)); got != "garbage" {
		t.Fatalf("locked state.db replaced with %q", got)
	}
	if entries, readErr := os.ReadDir(filepath.Join(dir, "quarantine")); readErr != nil || len(entries) != 0 {
		t.Fatalf("locked state.db quarantined: %v, %v", entries, readErr)
	}
	for _, name := range []string{"state.db.bak", "state.db.bak.old"} {
		if got := string(readFile(t, filepath.Join(dir, name, "CURRENT"))); got != name {
			t.Fatalf("backup %s changed to %q", name, got)
		}
	}
}
