//go:build !linux && !darwin

package runner

import (
	"io/fs"
	"time"
)

const workspaceReadFlag = 0

func nonFileIdentity(_ fs.FileInfo) []byte {
	return nil
}

func changeTime(_ fs.FileInfo) (time.Time, bool) {
	return time.Time{}, false
}
