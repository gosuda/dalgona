package runner

import (
	"io/fs"
	"os"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

var (
	ErrPinnedSymlink = fsutil.ErrSymlink
	ErrPinnedEscape  = fsutil.ErrEscape
	errNotRegular    = fsutil.ErrNotRegular
)

func OpenPinned(root, rel string) (*os.File, error) {
	return fsutil.OpenPinned(root, rel)
}

func openNoFollow(path string) (*os.File, error) {
	return fsutil.OpenNoFollow(path)
}

func statNoFollow(path string) (fs.FileInfo, error) {
	return fsutil.LstatNoFollow(path)
}
