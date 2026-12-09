//go:build unix

package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenPinnedMapsTrailingSymlinkComponentError(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.txt")
	if err := os.WriteFile(target, []byte("data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation requires additional privileges: %v", err)
	}
	if _, err := OpenPinned(root, "link/child"); !errors.Is(err, ErrPinnedSymlink) {
		t.Fatalf("symlink component error = %v, want ErrPinnedSymlink", err)
	}
	if _, err := OpenPinned(root, "target.txt/child"); err == nil || errors.Is(err, ErrPinnedSymlink) {
		t.Fatalf("plain file component error = %v, want non-symlink error", err)
	}
}
