//go:build windows

package runner

import (
	"bytes"
	"io/fs"
	"os"
	"time"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

const (
	replaceRetryInterval = 10 * time.Millisecond
	replaceRetryDeadline = fsutil.RenameRetryBudget
	replaceKeepLimit     = 4 * 1024
)

func publishReplace(tmp, dst string, perm fs.FileMode) error {
	if replaceUnchanged(tmp, dst, perm) {
		return nil
	}
	return fsutil.ReplaceFile(tmp, dst, perm)
}

func replaceUnchanged(tmp, dst string, perm fs.FileMode) bool {
	if !sameReplaceSize(tmp, dst) {
		return false
	}
	if !replaceModeKept(dst, perm) {
		return false
	}
	return sameReplaceContent(tmp, dst)
}

func sameReplaceSize(tmp, dst string) bool {
	tmpInfo, tmpErr := fsutil.LstatNoFollow(tmp)
	if tmpErr != nil || !tmpInfo.Mode().IsRegular() {
		return false
	}
	dstInfo, dstErr := fsutil.LstatNoFollow(dst)
	if dstErr != nil || !dstInfo.Mode().IsRegular() {
		return false
	}
	if tmpInfo.Size() != dstInfo.Size() || tmpInfo.Size() > replaceKeepLimit {
		return false
	}
	return true
}

func replaceModeKept(dst string, perm fs.FileMode) bool {
	info, err := fsutil.LstatNoFollow(dst)
	if err != nil {
		return false
	}
	return replaceWritable(info.Mode()) == replaceWritable(perm)
}

func replaceWritable(mode fs.FileMode) bool {
	return mode.Perm()&0o200 != 0
}

func sameReplaceContent(tmp, dst string) bool {
	tmpData, tmpErr := os.ReadFile(tmp)
	if tmpErr != nil {
		return false
	}
	dstData, dstErr := os.ReadFile(dst)
	if dstErr != nil {
		return false
	}
	return bytes.Equal(tmpData, dstData)
}
