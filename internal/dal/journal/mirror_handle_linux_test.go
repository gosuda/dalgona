//go:build linux

package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFailedMirrorOpenReleasesDirectoryHandles(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 1)
	closeStore(t, store)
	path := filepath.Join(dir, "state.db")
	damageMirrorMetadata(t, path, "invalid-format")
	if m, err := openDB(path); err == nil {
		_ = m.Close()
		t.Fatal("open of damaged mirror succeeded")
	}
	if held := heldPaths(t, path); len(held) != 0 {
		t.Fatalf("failed open still holds %v", held)
	}
}

func heldPaths(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	var held []string
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err == nil && (target == path || strings.HasPrefix(target, path+string(filepath.Separator))) {
			held = append(held, target)
		}
	}
	return held
}
