package runner

import (
	"os"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

var (
	ErrPinnedSymlink = fsutil.ErrSymlink
	ErrPinnedEscape  = fsutil.ErrEscape
)

func OpenPinned(root, rel string) (*os.File, error) {
	return fsutil.OpenPinned(root, rel)
}
