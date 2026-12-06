package runner

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const workspaceReadFlag = syscall.O_NONBLOCK

func renameDirNoReplace(root *os.Root, oldName, newName string) error {
	return renameDirFDs(root, oldName, newName, func(ofd, nfd *os.File, oldBase, newBase string) error {
		if err := unix.RenameatxNp(int(ofd.Fd()), oldBase, int(nfd.Fd()), newBase, unix.RENAME_EXCL); err != nil { //nolint:gosec // descriptors come from root-confined opens
			if errors.Is(err, unix.EEXIST) {
				return ErrWorkspaceExists
			}
			return err
		}
		return nil
	})
}

func nonFileIdentity(info fs.FileInfo) []byte {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return nil
	}
	var raw bytes.Buffer
	_ = binary.Write(&raw, binary.BigEndian, st.Dev)
	_ = binary.Write(&raw, binary.BigEndian, st.Ino)
	_ = binary.Write(&raw, binary.BigEndian, st.Ctimespec)
	return raw.Bytes()
}

func changeTime(info fs.FileInfo) (time.Time, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return time.Time{}, false
	}
	return time.Unix(st.Ctimespec.Unix()), true
}
