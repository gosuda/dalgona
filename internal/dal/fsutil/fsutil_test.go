package fsutil

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanRelativeBoundaries(t *testing.T) {
	valid := []string{".", "a", "a/b.txt", "sub/./c.txt"}
	for _, rel := range valid {
		if _, err := CleanRelative(rel); err != nil {
			t.Fatalf("CleanRelative(%q) = %v, want nil", rel, err)
		}
	}
	invalid := []string{"..", "../escape", "sub/../../escape", "/abs", "//abs", "/sub/../escape", "sub/../../../escape", "a\x00b"}
	for _, rel := range invalid {
		if _, err := CleanRelative(rel); !errors.Is(err, ErrEscape) {
			t.Fatalf("CleanRelative(%q) = %v, want ErrEscape", rel, err)
		}
	}
}

func TestOpenRootDirRejectsFilesAndMissing(t *testing.T) {
	dir := t.TempDir()
	root, err := OpenRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = root.Close()

	filePath := filepath.Join(dir, "plain.txt")
	if writeErr := os.WriteFile(filePath, []byte("x"), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, openErr := OpenRootDir(filePath); openErr == nil {
		t.Fatal("OpenRootDir on regular file succeeded, want error")
	}
	if _, openErr := OpenRootDir(filepath.Join(dir, "absent")); !errors.Is(openErr, fs.ErrNotExist) {
		t.Fatalf("OpenRootDir on missing dir = %v, want ErrNotExist", openErr)
	}
}

func setupPinnedFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "ok.txt"), []byte("fine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, outside, secret
}

func TestOpenPinnedReadsAndRefusesEscapes(t *testing.T) {
	root, _, _ := setupPinnedFixture(t)
	f, err := OpenPinned(root, "sub/ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(f)
	_ = f.Close()
	if readErr != nil || string(data) != "fine\n" {
		t.Fatalf("OpenPinned read = %q, %v; want fine\\n", data, readErr)
	}

	for _, rel := range []string{"../escape", "sub/../../escape", "/abs", "//abs"} {
		if _, pinErr := OpenPinned(root, rel); !errors.Is(pinErr, ErrEscape) {
			t.Fatalf("OpenPinned(%q) = %v, want ErrEscape", rel, pinErr)
		}
	}
	if _, missErr := OpenPinned(root, "sub/missing.txt"); !errors.Is(missErr, fs.ErrNotExist) {
		t.Fatalf("OpenPinned missing = %v, want ErrNotExist", missErr)
	}
}

func TestOpenPinnedRefusesSymlinks(t *testing.T) {
	root, outside, secret := setupPinnedFixture(t)
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := OpenPinned(root, "link.txt"); !errors.Is(err, ErrSymlink) {
		t.Fatalf("OpenPinned leaf symlink = %v, want ErrSymlink", err)
	}
	if _, err := OpenPinned(root, "link.txt/child"); !errors.Is(err, ErrSymlink) {
		t.Fatalf("OpenPinned file-symlink component = %v, want ErrSymlink", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := OpenPinned(root, "evil/secret.txt"); !errors.Is(err, ErrSymlink) {
		t.Fatalf("OpenPinned dir symlink = %v, want ErrSymlink", err)
	}
}

func TestWriteExclusiveRoot(t *testing.T) {
	dir := t.TempDir()
	root, err := OpenRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	if writeErr := WriteExclusiveRoot(root, "a.txt", []byte("hello\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if dupErr := WriteExclusiveRoot(root, "a.txt", []byte("dup\n"), 0o600); !errors.Is(dupErr, fs.ErrExist) {
		t.Fatalf("duplicate WriteExclusiveRoot = %v, want ErrExist", dupErr)
	}
	data, readErr := ReadRegularRoot(root, "a.txt")
	if readErr != nil || string(data) != "hello\n" {
		t.Fatalf("ReadRegularRoot = %q, %v; want hello\\n", data, readErr)
	}
}

func TestReadRegularRootRefusesNonRegularAndSymlink(t *testing.T) {
	dir := t.TempDir()
	root, err := OpenRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	if writeErr := WriteExclusiveRoot(root, "a.txt", []byte("hello\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if mkdirErr := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	if _, dirErr := ReadRegularRoot(root, "subdir"); !errors.Is(dirErr, ErrNotRegular) {
		t.Fatalf("ReadRegularRoot on dir = %v, want ErrNotRegular", dirErr)
	}
	if symErr := os.Symlink(filepath.Join(dir, "a.txt"), filepath.Join(dir, "link.txt")); symErr == nil {
		if _, linkErr := ReadRegularRoot(root, "link.txt"); !errors.Is(linkErr, ErrSymlink) {
			t.Fatalf("ReadRegularRoot on symlink = %v, want ErrSymlink", linkErr)
		}
	}
}
