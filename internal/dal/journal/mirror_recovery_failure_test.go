package journal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRecoveryPreservesAnotherProcessMirror(t *testing.T) {
	const variable = "JOURNAL_BUSY_RECOVERY_HOME"
	if home := os.Getenv(variable); home != "" {
		_, err := Open(home)
		requireHomeOwned(t, home, err)
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writeFile(t, path, []byte("owner"))
	backup := filepath.Join(dir, "state.db.bak")
	if err := os.Mkdir(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(backup, "CURRENT"), []byte("backup"))
	gate := holdMirrorGate(t, dir)
	defer func() {
		if err := releaseLock(gate); err != nil {
			t.Error(err)
		}
	}()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestRecoveryPreservesAnotherProcessMirror$")
	cmd.Env = append(os.Environ(), variable+"="+dir)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("contender: %v: %s", runErr, out)
	}
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "owner" {
		t.Fatalf("another process replaced the locked mirror: %q, %v", got, readErr)
	}
}

func TestBackupCopyFailureDoesNotBlockJournalRebuild(t *testing.T) {
	for _, fault := range []error{os.ErrPermission, syscall.ENOSPC} {
		t.Run(fault.Error(), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "state.db")
			writeFile(t, path, []byte("damaged"))
			before, err := statIdentity(path)
			if err != nil {
				t.Fatal(err)
			}
			backup := filepath.Join(dir, "state.db.bak")
			if mkdirErr := os.MkdirAll(filepath.Dir(journalFile(dir)), 0o700); mkdirErr != nil {
				t.Fatal(mkdirErr)
			}
			if mkdirErr := os.Mkdir(backup, 0o700); mkdirErr != nil {
				t.Fatal(mkdirErr)
			}
			marker := filepath.Join(backup, "CURRENT")
			writeFile(t, marker, []byte("preserve"))
			line, _ := specLine(1, genesisPrev, event(1))
			writeFile(t, journalFile(dir), line)
			original := copyBackup
			t.Cleanup(func() { copyBackup = original })
			attempted := false
			copyBackup = func(string, string) error { attempted = true; return fault }
			s := mustOpen(t, dir)
			requireHead(t, s, 1)
			requireQuarantinedMirror(t, dir, before)
			if !attempted || !bytes.Equal(line, readFile(t, journalFile(dir))) || string(readFile(t, marker)) != "preserve" {
				t.Fatal("backup copy skipped or source data lost")
			}
		})
	}
}
