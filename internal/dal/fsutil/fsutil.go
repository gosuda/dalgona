package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrSymlink    = errors.New("path contains a symlink")
	ErrEscape     = errors.New("path escapes its root")
	ErrNotRegular = errors.New("not a regular file")
)

func LstatNoFollow(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlink, path)
	}
	return info, nil
}

func CleanRelative(rel string) (string, error) {
	if strings.IndexByte(rel, 0) >= 0 {
		return "", fmt.Errorf("%w: path contains a NUL byte", ErrEscape)
	}
	clean := filepath.Clean(rel)
	if clean == "." {
		return clean, nil
	}
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrEscape, rel)
	}
	if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, string(filepath.Separator)) || filepath.VolumeName(clean) != "" {
		return "", fmt.Errorf("%w: %s", ErrEscape, rel)
	}
	return clean, nil
}

func OpenRootDir(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	info, err := root.Lstat(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !info.IsDir() {
		_ = root.Close()
		return nil, errors.New("not a directory")
	}
	return root, nil
}

func OpenPinned(root, rel string) (*os.File, error) {
	clean, err := CleanRelative(rel)
	if err != nil {
		return nil, err
	}
	return openPinned(root, clean)
}

func ReadRegularRoot(root *os.Root, base string) ([]byte, error) {
	info, err := root.Lstat(base)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlink, base)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, base)
	}
	file, err := root.OpenFile(base, os.O_RDONLY|nonBlockOpenFlag, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, base)
	}
	return io.ReadAll(file)
}

func WriteExclusiveRoot(root *os.Root, base string, data []byte, perm fs.FileMode) error {
	file, err := root.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm.Perm())
	if err != nil {
		return err
	}
	if err := writeSyncedFile(file, data, perm); err != nil {
		_ = root.Remove(base)
		return err
	}
	return nil
}

func writeSyncedFile(file *os.File, data []byte, perm fs.FileMode) error {
	if err := file.Chmod(perm); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
