//go:build unix

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const fifoWaitBound = 3 * time.Second

func runBoundedFifoCheck(t *testing.T, fifo string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(fifoWaitBound):
		if fd, err := unix.Open(fifo, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
			_ = unix.Close(fd)
		}
		<-done
		t.Fatalf("operation blocked on FIFO without a writer")
	}
}

type regularTarget struct {
	name string
	base string
	path string
	want error
}

func setupRegularTargets(t *testing.T) (string, string, []regularTarget) {
	t.Helper()
	dir := t.TempDir()
	reg := filepath.Join(dir, "reg.txt")
	if err := os.WriteFile(reg, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(reg, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	targets := []regularTarget{
		{"fifo", "pipe", fifo, ErrNotRegular},
		{"directory", "sub", sub, ErrNotRegular},
		{"symlink", "link.txt", link, ErrSymlink},
	}
	return dir, fifo, targets
}

func checkRegularTarget(t *testing.T, dirFile *os.File, root *os.Root, fifo string, target regularTarget) {
	t.Helper()
	t.Run("OpenNoFollow/"+target.name, func(t *testing.T) {
		var openErr error
		runBoundedFifoCheck(t, fifo, func() {
			var f *os.File
			f, openErr = OpenNoFollow(target.path)
			if f != nil {
				_ = f.Close()
			}
		})
		if !errors.Is(openErr, target.want) {
			t.Fatalf("OpenNoFollow(%s) = %v, want %v", target.name, openErr, target.want)
		}
	})
	t.Run("ReadRegularAt/"+target.name, func(t *testing.T) {
		var readErr error
		runBoundedFifoCheck(t, fifo, func() { _, readErr = ReadRegularAt(dirFile, target.base) })
		if !errors.Is(readErr, target.want) {
			t.Fatalf("ReadRegularAt(%s) = %v, want %v", target.name, readErr, target.want)
		}
	})
	t.Run("ReadRegularRoot/"+target.name, func(t *testing.T) {
		var readErr error
		runBoundedFifoCheck(t, fifo, func() { _, readErr = ReadRegularRoot(root, target.base) })
		if !errors.Is(readErr, target.want) {
			t.Fatalf("ReadRegularRoot(%s) = %v, want %v", target.name, readErr, target.want)
		}
	})
}

func TestUnixNonBlockingRegularChecks(t *testing.T) {
	dir, fifo, targets := setupRegularTargets(t)
	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dirFile.Close() }()

	root, err := OpenRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	for _, target := range targets {
		checkRegularTarget(t, dirFile, root, fifo, target)
	}

	var pinned *os.File
	var pinErr error
	runBoundedFifoCheck(t, fifo, func() { pinned, pinErr = OpenPinned(dir, "pipe") })
	if pinned != nil {
		_ = pinned.Close()
	}
	if pinErr != nil {
		t.Fatalf("OpenPinned(pipe) = %v, want non-blocking open", pinErr)
	}
}

func TestUnixWriteExclusiveAt(t *testing.T) {
	dir := t.TempDir()
	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dirFile.Close() }()

	if writeErr := WriteExclusiveAt(dirFile, "created.txt", []byte("abc"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if dupErr := WriteExclusiveAt(dirFile, "created.txt", []byte("dup"), 0o600); !errors.Is(dupErr, fs.ErrExist) {
		t.Fatalf("duplicate WriteExclusiveAt = %v, want ErrExist", dupErr)
	}
	got, readErr := ReadRegularAt(dirFile, "created.txt")
	if readErr != nil || string(got) != "abc" {
		t.Fatalf("ReadRegularAt = %q, %v; want abc", got, readErr)
	}
}

func TestUnixOpenDirAtRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dirFile.Close() }()

	subFile, err := OpenDirAt(dirFile, "sub")
	if err != nil {
		t.Fatal(err)
	}
	_ = subFile.Close()

	if symErr := os.Symlink(sub, filepath.Join(dir, "symdir")); symErr != nil {
		t.Skipf("symlink unavailable: %v", symErr)
	}
	if _, linkErr := OpenDirAt(dirFile, "symdir"); !errors.Is(linkErr, ErrSymlink) {
		t.Fatalf("OpenDirAt symlink = %v, want ErrSymlink", linkErr)
	}
}

func TestClassifyOpenatError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()

	for _, errno := range []error{unix.ELOOP, unix.ENOTDIR} {
		if clsErr := classifyOpenatError(d, "link", errno); !errors.Is(clsErr, ErrSymlink) {
			t.Fatalf("symlink errno %v -> %v, want ErrSymlink", errno, clsErr)
		}
		if clsErr := classifyOpenatError(d, "target.txt", errno); errors.Is(clsErr, ErrSymlink) {
			t.Fatalf("plain file errno %v -> %v, want original", errno, clsErr)
		}
	}
}
