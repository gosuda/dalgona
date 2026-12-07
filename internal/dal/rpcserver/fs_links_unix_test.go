//go:build unix

package rpcserver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
)

type fsMeta struct {
	IsDirectory  bool  `json:"isDirectory"`
	IsFile       bool  `json:"isFile"`
	IsSymlink    bool  `json:"isSymlink"`
	ModifiedAtMs int64 `json:"modifiedAtMs"`
}

func symlinkTo(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestFsGetMetadataFollowsLinksExceptIsSymlink(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	dir := t.TempDir()
	targetTime := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	file := filepath.Join(dir, "file.txt")
	sub := filepath.Join(dir, "sub")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, sub} {
		if err := os.Chtimes(path, targetTime, targetTime); err != nil {
			t.Fatal(err)
		}
	}
	symlinkTo(t, file, filepath.Join(dir, "to-file"))
	symlinkTo(t, sub, filepath.Join(dir, "to-dir"))
	dangling := filepath.Join(dir, "dangling")
	symlinkTo(t, filepath.Join(dir, "absent"), dangling)
	own, err := os.Lstat(dangling)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want fsMeta
	}{
		{"to-file", fsMeta{IsFile: true, IsSymlink: true, ModifiedAtMs: targetTime.UnixMilli()}},
		{"to-dir", fsMeta{IsDirectory: true, IsSymlink: true, ModifiedAtMs: targetTime.UnixMilli()}},
		{"dangling", fsMeta{IsSymlink: true, ModifiedAtMs: own.ModTime().UnixMilli()}},
	} {
		var got fsMeta
		c.ok("fs/getMetadata", map[string]any{"path": filepath.Join(dir, tc.name)}, &got)
		if got != tc.want {
			t.Fatalf("fs/getMetadata %s = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestFsOtherOSFailureIsInternalError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 file")
	}
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	locked := filepath.Join(t.TempDir(), "locked.txt")
	if err := os.WriteFile(locked, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	c.fails("fs/readFile", map[string]any{"path": locked}, -32603, "open "+locked+": permission denied")
}
