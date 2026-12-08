//go:build !windows

package fsutil

import (
	"io/fs"
	"os"
	"time"
)

const RenameRetryBudget = time.Second

func RetryRename(rename func() error, _ func() bool) error {
	return rename()
}

func ReplaceFile(tmp, dst string, _ fs.FileMode) error {
	return os.Rename(tmp, dst)
}

func ReplaceInRoot(root *os.Root, oldName, newName string) error {
	return root.Rename(oldName, newName)
}
