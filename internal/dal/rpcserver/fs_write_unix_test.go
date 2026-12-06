//go:build unix

package rpcserver

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func checkWritten(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != content || info.Mode() != mode {
		t.Fatalf("%s holds %q with mode %v (%v), want %q with mode %v", path, data, info.Mode(), err, content, mode)
	}
}

func TestFsWriteFileReplacesThroughRenameAndKeepsTheMode(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "fresh.txt")
	private := filepath.Join(dir, "private.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(private, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(private, link); err != nil {
		t.Fatal(err)
	}
	c := newRig(t, config.ApprovalYolo).connect()
	for _, path := range []string{fresh, private} {
		c.ok("fs/writeFile", map[string]any{"path": path, "dataBase64": base64.StdEncoding.EncodeToString([]byte("new"))}, nil)
	}
	checkWritten(t, fresh, "new", 0o644)
	checkWritten(t, private, "new", 0o600)
	checkWritten(t, link, "old", 0o600)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"fresh.txt", "link.txt", "private.txt"}; !slices.Equal(names, want) {
		t.Fatalf("directory holds %v after fs/writeFile, want %v", names, want)
	}
}
