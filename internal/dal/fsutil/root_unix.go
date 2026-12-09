//go:build unix

package fsutil

import "golang.org/x/sys/unix"

const nonBlockOpenFlag = unix.O_NONBLOCK
