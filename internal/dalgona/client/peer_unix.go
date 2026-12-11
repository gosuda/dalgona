//go:build unix

package client

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func peerUID(conn net.Conn) (int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1, errors.New("daemon: peer requires unix connection")
	}
	raw, rawErr := uc.SyscallConn()
	if rawErr != nil {
		return -1, rawErr
	}
	var uid int
	var inner error
	if ctlErr := raw.Control(func(fd uintptr) {
		got, fdErr := peerUIDFromFD(int(fd))
		if fdErr != nil {
			inner = fdErr
			return
		}
		uid = got
	}); ctlErr != nil {
		return -1, ctlErr
	}
	if inner != nil {
		return -1, inner
	}
	return uid, nil
}

func verifyDialedPeer(conn net.Conn) error {
	got, err := peerUID(conn)
	if err != nil {
		return err
	}
	return checkUID(got, os.Getuid())
}

func VerifyAcceptedPeer(conn net.Conn, daemonMarked bool, confined ...ConfinedPIDCheck) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("daemon: peer requires unix connection")
	}
	raw, rawErr := uc.SyscallConn()
	if rawErr != nil {
		return rawErr
	}
	confinedCheck := resolveConfinedCheck(confined)
	var result error
	if ctlErr := raw.Control(func(fd uintptr) {
		uid, pid, credErr := peerCredsFromFD(int(fd))
		if credErr != nil {
			result = credErr
			return
		}
		if idErr := checkUID(uid, os.Getuid()); idErr != nil {
			result = idErr
			return
		}
		result = checkPeerSandbox(int(fd), pid, daemonMarked, confinedCheck)
	}); ctlErr != nil {
		return ctlErr
	}
	return result
}

func resolveConfinedCheck(checks []ConfinedPIDCheck) ConfinedPIDCheck {
	var first ConfinedPIDCheck
	for i, fn := range checks {
		if fn == nil {
			continue
		}
		if first == nil {
			first = fn
			continue
		}
		return joinConfinedChecks(first, checks[i:])
	}
	return first
}

func joinConfinedChecks(first ConfinedPIDCheck, rest []ConfinedPIDCheck) ConfinedPIDCheck {
	return func(pid int) bool {
		if first(pid) {
			return true
		}
		for _, fn := range rest {
			if fn != nil && fn(pid) {
				return true
			}
		}
		return false
	}
}

func VerifyHome(home string) error {
	var stat unix.Stat_t
	if err := unix.Stat(home, &stat); err != nil {
		return fmt.Errorf("daemon home: %w", err)
	}
	if err := checkUID(int(stat.Uid), os.Getuid()); err != nil {
		return err
	}
	if perm := stat.Mode & 0o777; perm != 0o700 {
		return fmt.Errorf("daemon home mode %04o is not 0700", perm)
	}
	return nil
}

func verifySocket(path string) error {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return fmt.Errorf("daemon socket: %w", err)
	}
	return checkUID(int(stat.Uid), os.Getuid())
}
