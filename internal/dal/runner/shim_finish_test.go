package runner

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestFinishShimSkipsFilesystemSyncWhenUnset(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DALGONA_SYNCFS", "")
	saved := syncFSLocation
	t.Cleanup(func() { syncFSLocation = saved })
	called := false
	syncFSLocation = func(string) error {
		called = true
		return errors.New("unexpected syncfs call")
	}
	exit := Exit{Code: 7, Signal: "terminated", EndedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := finishShim(dir, exit); err != nil {
		t.Fatalf("finishShim error = %v, want nil", err)
	}
	if called {
		t.Fatal("finishShim synced filesystem with DALGONA_SYNCFS unset")
	}
	requireExitState(t, dir, `{"code":7,"signal":"terminated","ended_at":"2026-01-02T03:04:05Z"}`)
}

func TestFinishShimSyncsFilesystemOnceAfterExitRename(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DALGONA_SYNCFS", dir)
	saved := syncFSLocation
	t.Cleanup(func() { syncFSLocation = saved })
	errSync := errors.New("injected syncfs failure")
	var seen, paths []string
	syncFSLocation = func(path string) error {
		paths = append(paths, path)
		data, err := os.ReadFile(filepath.Join(dir, "exit"))
		if err != nil {
			seen = append(seen, err.Error())
			return errSync
		}
		seen = append(seen, string(data))
		return errSync
	}
	exit := Exit{Code: 7, Signal: "terminated", EndedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := finishShim(dir, exit); !errors.Is(err, errSync) {
		t.Fatalf("finishShim error = %v, want the syncfs failure", err)
	}
	want := `{"code":7,"signal":"terminated","ended_at":"2026-01-02T03:04:05Z"}`
	if !slices.Equal(seen, []string{want}) {
		t.Fatalf("exit record at each syncfs call = %q, want one call that sees %s", seen, want)
	}
	if !slices.Equal(paths, []string{dir}) {
		t.Fatalf("syncfs paths = %q, want [%s]", paths, dir)
	}
	requireExitState(t, dir, want)
}

func requireExitState(t *testing.T, dir string, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "exit"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("exit record = %q, want %s", data, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "exit" {
		t.Fatalf("call directory at return holds %v, want only exit", entries)
	}
}
