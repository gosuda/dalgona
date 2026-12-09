//go:build windows

package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	RenameRetryBudget    = time.Second
	initialRenameBackoff = time.Millisecond
	maxRenameBackoff     = 50 * time.Millisecond
	readOnlyRestoreMode  = 0o400
	writableOwnerMode    = 0o600
)

func RetryRename(rename func() error, isDir func() bool) error {
	err := rename()
	if !shouldRetryRename(err, isDir) {
		return err
	}
	return retryRenameLoop(err, rename)
}

func shouldRetryRename(err error, isDir func() bool) bool {
	if err == nil || !isTransientRenameError(err) {
		return false
	}
	return isDir == nil || !isDir()
}

func retryRenameLoop(lastErr error, rename func() error) error {
	deadline := time.Now().Add(RenameRetryBudget)
	backoff := initialRenameBackoff
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return lastErr
		}
		time.Sleep(min(backoff, remaining))
		if !time.Now().Before(deadline) {
			return lastErr
		}
		err := rename()
		if err == nil || !isTransientRenameError(err) {
			return err
		}
		lastErr = err
		backoff = min(backoff*2, maxRenameBackoff)
	}
}

func isTransientRenameError(err error) bool {
	errno, ok := errors.AsType[syscall.Errno](err)
	if !ok {
		return false
	}
	return errno == syscall.ERROR_ACCESS_DENIED || errno == windows.ERROR_SHARING_VIOLATION
}

func ReplaceFile(tmp, dst string, perm fs.FileMode) error {
	lstat := func() (fs.FileInfo, error) { return LstatNoFollow(dst) }
	chmod := func(mode fs.FileMode) error { return os.Chmod(dst, mode) }
	rename := func() error { return os.Rename(tmp, dst) }
	return replaceWithReadOnly(lstat, chmod, rename, perm, true)
}

func ReplaceInRoot(root *os.Root, oldName, newName string) error {
	lstat := func() (fs.FileInfo, error) { return root.Lstat(newName) }
	chmod := func(mode fs.FileMode) error { return root.Chmod(newName, mode) }
	rename := func() error { return root.Rename(oldName, newName) }
	return replaceWithReadOnly(lstat, chmod, rename, 0, false)
}

func replaceWithReadOnly(lstat func() (fs.FileInfo, error), chmod func(fs.FileMode) error, rename func() error, perm fs.FileMode, preserve bool) error {
	cleared := clearReadOnlyTarget(lstat, chmod)
	isDir := func() bool {
		info, err := lstat()
		return err == nil && info.IsDir()
	}
	if err := RetryRename(rename, isDir); err != nil {
		if cleared {
			return errors.Join(err, chmod(readOnlyRestoreMode))
		}
		return err
	}
	if cleared && preserve {
		return preserveReadOnlyTarget(lstat, chmod, perm)
	}
	return nil
}

func clearReadOnlyTarget(lstat func() (fs.FileInfo, error), chmod func(fs.FileMode) error) bool {
	info, err := lstat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o200 != 0 {
		return false
	}
	return chmod(writableOwnerMode) == nil
}

func preserveReadOnlyTarget(lstat func() (fs.FileInfo, error), chmod func(fs.FileMode) error, perm fs.FileMode) error {
	if perm.Perm()&0o200 != 0 {
		return nil
	}
	info, err := lstat()
	if err != nil {
		return fmt.Errorf("fsutil: stat replaced file: %w", err)
	}
	if info.Mode().Perm()&0o200 == 0 {
		return nil
	}
	if err := chmod(readOnlyRestoreMode); err != nil {
		return fmt.Errorf("fsutil: restore read-only file: %w", err)
	}
	return nil
}
