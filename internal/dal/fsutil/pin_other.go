//go:build !unix && !windows

package fsutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func openPinned(root, rel string) (*os.File, error) {
	cur := root
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", ErrSymlink, rel)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: %s", ErrEscape, rel)
		}
	}
	leaf := filepath.Join(cur, parts[len(parts)-1])
	info, err := os.Lstat(leaf)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlink, rel)
	}
	return os.Open(leaf)
}

func OpenNoFollow(path string) (*os.File, error) {
	if _, err := LstatNoFollow(path); err != nil {
		return nil, err
	}
	return os.Open(path)
}
