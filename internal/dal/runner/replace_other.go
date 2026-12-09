//go:build !windows

package runner

import (
	"io/fs"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

func publishReplace(tmp, dst string, perm fs.FileMode) error {
	return fsutil.ReplaceFile(tmp, dst, perm)
}
