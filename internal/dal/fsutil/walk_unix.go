//go:build unix

package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func OpenDirAt(dir *os.File, name string) (*os.File, error) {
	return openAtNoFollow(dir, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
}

func OpenNoFollow(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fmt.Errorf("%w: %s", ErrSymlink, path)
		}
		return nil, err
	}
	return regularFileFromFD(fd, path)
}

func ReadRegularAt(dir *os.File, base string) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fmt.Errorf("%w: %s", ErrSymlink, base)
		}
		return nil, err
	}
	file, err := regularFileFromFD(fd, base)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(file)
}

func WriteExclusiveAt(dir *os.File, base string, data []byte, perm fs.FileMode) error {
	fd, err := unix.Openat(int(dir.Fd()), base, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, uint32(perm.Perm()))
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), base)
	if err := writeSyncedFile(file, data, perm); err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), base, 0)
		return err
	}
	return nil
}

func regularFileFromFD(fd int, name string) (*os.File, error) {
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, name)
	}
	return file, nil
}

func walkNoFollow(dir *os.File, rel string) (*os.File, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := dir
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= unix.O_NONBLOCK
		}
		next, err := openAtNoFollow(cur, part, flags)
		_ = cur.Close()
		if err != nil {
			if errors.Is(err, ErrSymlink) {
				return nil, fmt.Errorf("%w: %s", ErrSymlink, rel)
			}
			return nil, fmt.Errorf("fsutil: pinned open %s: %w", rel, err)
		}
		cur = next
	}
	return cur, nil
}

func openAtNoFollow(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
	if err != nil {
		return nil, classifyOpenatError(dir, name, err)
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

func classifyOpenatError(dir *os.File, name string, err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		var st unix.Stat_t
		if fstatErr := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); fstatErr == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return fmt.Errorf("%w: %s", ErrSymlink, name)
		}
	}
	return err
}
