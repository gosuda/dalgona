package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRecoversDamagedMirrorMetadata(t *testing.T) {
	for _, damage := range []string{"missing-manifest", "garbage-current", "invalid-format"} {
		t.Run(damage, func(t *testing.T) {
			dir := t.TempDir()
			store := mustOpen(t, dir)
			events := appendEvents(t, store, "s", 3)
			closeStore(t, store)
			path := filepath.Join(dir, "state.db")
			damageMirrorMetadata(t, path, damage)
			before, err := statIdentity(path)
			if err != nil {
				t.Fatal(err)
			}
			corruptSecondLine(t, journalFile(dir))
			store = mustOpen(t, dir)
			defer closeStore(t, store)
			requireEvents(t, replayEvents(t, store, "s"), events)
			requireQuarantinedMirror(t, dir, before)
		})
	}
}

func damageMirrorMetadata(t *testing.T, path, damage string) {
	t.Helper()
	if damage == "garbage-current" {
		replaceWithGarbageCurrent(t, path)
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		file := filepath.Join(path, name)
		switch {
		case damage == "missing-manifest" && strings.HasPrefix(name, "MANIFEST-"):
			err = os.Remove(file)
		case damage == "invalid-format" && strings.HasPrefix(name, "marker.format-version."):
			err = os.Rename(file, file[:strings.LastIndexByte(file, '.')+1]+"bad")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func replaceWithGarbageCurrent(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(path, "CURRENT"), []byte("garbage"))
}

func requireQuarantinedMirror(t *testing.T, dir string, before os.FileInfo) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "quarantine"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if info, statErr := entry.Info(); statErr == nil && os.SameFile(before, info) {
			return
		}
	}
	t.Fatal("damaged mirror directory not preserved in quarantine")
}

func statIdentity(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}
