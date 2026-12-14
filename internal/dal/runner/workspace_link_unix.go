//go:build unix

package runner

import (
	"io/fs"
	"syscall"
)

func unlinkedWorkspaceRoot(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 0
}
