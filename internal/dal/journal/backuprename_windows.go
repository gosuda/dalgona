//go:build windows

package journal

import (
	"os"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

var backupRename = os.Rename

func renameBackupDir(oldpath, newpath string) error {
	return fsutil.RetryRename(func() error { return backupRename(oldpath, newpath) }, nil)
}
