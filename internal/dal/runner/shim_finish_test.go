package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFinishShimSyncsFilesystemOnceAfterExitRename(t *testing.T) {
	dir := t.TempDir()
	saved := syncFS
	t.Cleanup(func() { syncFS = saved })
	errSync := errors.New("injected syncfs failure")
	var seen []string
	syncFS = func() error {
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
	if len(seen) != 1 || seen[0] != want {
		t.Fatalf("exit record at each syncfs call = %q, want one call that sees %s", seen, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "exit" {
		t.Fatalf("call directory at return holds %v, want only exit", entries)
	}
}
