//go:build linux

package client

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

const maxPeerAncestryDepth = 64

var errSandboxed = errors.New("daemon: refusing sandboxed peer")

func peerUIDFromFD(fd int) (int, error) {
	uid, _, err := peerCredsFromFD(fd)
	return uid, err
}

func peerCredsFromFD(fd int) (int, int, error) {
	ucred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return -1, 0, err
	}
	return int(ucred.Uid), int(ucred.Pid), nil
}

func DaemonMarked() bool {
	marked, err := peerSelfNoNewPrivs()
	return err == nil && marked
}

func checkPeerSandbox(fd int, pid int, daemonMarked bool, confinedPID ConfinedPIDCheck) error {
	probe, err := probePeerSandbox(fd, pid, daemonMarked, confinedPID)
	return refuseSandboxedPeer(sandboxMarks{
		peer:     probe.noNewPrivs,
		daemon:   daemonMarked,
		confined: probe.confined,
		readErr:  err,
	})
}

type peerProbe struct {
	noNewPrivs bool
	confined   bool
}

type sandboxMarks struct {
	peer     bool
	daemon   bool
	confined bool
	readErr  error
}

func refuseSandboxedPeer(marks sandboxMarks) error {
	if marks.readErr != nil {
		return marks.readErr
	}
	if marks.confined {
		return fmt.Errorf("%w: peer descends from a confined sandbox", errSandboxed)
	}
	if marks.daemon {
		return nil
	}
	if marks.peer {
		return fmt.Errorf("%w: peer is inside a sandbox", errSandboxed)
	}
	return nil
}

func peerSelfNoNewPrivs() (bool, error) {
	set, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil {
		return false, fmt.Errorf("daemon: read no_new_privs: %w", err)
	}
	return set != 0, nil
}

func probePeerSandbox(fd int, pid int, daemonMarked bool, confinedPID ConfinedPIDCheck) (peerProbe, error) {
	pidfd, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PEERPIDFD)
	if err == nil {
		defer func() { _ = unix.Close(pidfd) }()
	}
	return heldPeerRead(err, func() (peerProbe, error) {
		return readPeerSandbox(pid, daemonMarked, confinedPID, noNewPrivsPid, parentPIDOf)
	}, func() error {
		return unix.PidfdSendSignal(pidfd, 0, nil, 0)
	})
}

func readPeerSandbox(pid int, daemonMarked bool, confinedPID ConfinedPIDCheck, readNNP func(int) (bool, error), readPPID func(int) (int, error)) (peerProbe, error) {
	nnp, err := readNNP(pid)
	if err != nil {
		return peerProbe{}, err
	}
	if confinedPID == nil || (!daemonMarked && nnp) {
		return peerProbe{noNewPrivs: nnp}, nil
	}
	confined, walkErr := walkConfinedAncestry(pid, confinedPID, readPPID)
	if walkErr != nil {
		return peerProbe{}, walkErr
	}
	return peerProbe{noNewPrivs: nnp, confined: confined}, nil
}

func heldPeerRead[T any](pidfdErr error, read func() (T, error), alive func() error) (T, error) {
	var zero T
	if pidfdErr != nil && !errors.Is(pidfdErr, unix.ENOPROTOOPT) {
		return zero, fmt.Errorf("daemon: read peer pidfd: %w", pidfdErr)
	}
	val, readErr := read()
	if readErr != nil {
		return zero, readErr
	}
	if pidfdErr != nil {
		return val, nil
	}
	if sigErr := alive(); sigErr != nil {
		return zero, fmt.Errorf("daemon: peer changed during check: %w", sigErr)
	}
	return val, nil
}

func walkConfinedAncestry(pid int, confinedPID ConfinedPIDCheck, readPPID func(int) (int, error)) (bool, error) {
	if pid <= 0 {
		return false, errors.New("daemon: invalid peer pid")
	}
	var visited [maxPeerAncestryDepth]int
	cur := pid
	for step := range maxPeerAncestryDepth {
		if confinedPID(cur) {
			return true, nil
		}
		if cur <= 1 {
			return false, nil
		}
		visited[step] = cur
		ppid, nextErr := nextAncestorPID(cur, visited[:step+1], readPPID)
		if nextErr != nil || ppid <= 0 {
			return false, nextErr
		}
		cur = ppid
	}
	return false, errors.New("daemon: peer ancestry depth exceeded")
}

func nextAncestorPID(cur int, visited []int, readPPID func(int) (int, error)) (int, error) {
	ppid, err := readPPID(cur)
	if err != nil {
		return 0, err
	}
	if ppid <= 0 {
		return 0, nil
	}
	if slices.Contains(visited, ppid) {
		return 0, errors.New("daemon: peer ancestry cycle detected")
	}
	return ppid, nil
}

func parentPIDOf(pid int) (int, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, fmt.Errorf("daemon: read peer stat: %w", err)
	}
	return parseProcStatPPID(string(data))
}

func parseProcStatPPID(stat string) (int, error) {
	openIdx := strings.IndexByte(stat, '(')
	closeIdx := strings.LastIndexByte(stat, ')')
	if openIdx < 0 || closeIdx <= openIdx {
		return 0, errors.New("daemon: malformed peer stat")
	}
	fields := strings.Fields(stat[closeIdx+1:])
	if len(fields) < 2 || len(fields[0]) != 1 {
		return 0, errors.New("daemon: malformed peer stat")
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid < 0 {
		return 0, errors.New("daemon: invalid peer parent pid")
	}
	return ppid, nil
}

func noNewPrivsPid(pid int) (bool, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return false, fmt.Errorf("daemon: read peer status: %w", err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != "NoNewPrivs" {
			continue
		}
		return strings.TrimSpace(value) != "0", nil
	}
	return false, errors.New("daemon: peer status hides no_new_privs")
}

var errSandboxedClient = errors.New("daemon: daemon refuses clients that run inside a sandbox")

func LogConfinedDaemon(daemonMarked bool, confined ...ConfinedPIDCheck) {
	if !daemonMarked {
		return
	}
	if resolveConfinedCheck(confined) != nil {
		slog.Warn("daemon: running with no_new_privs; refusing peers descended from confined sandboxes while allowing other no_new_privs peers")
		return
	}
	slog.Warn("daemon: running with no_new_privs; sandboxed commands can reach the daemon socket")
}

func annotateSandboxedClient(conn net.Conn) net.Conn {
	return &sandboxedClientConn{UnixConn: conn.(*net.UnixConn)}
}

type sandboxedClientConn struct {
	*net.UnixConn
	noted    atomic.Bool
	readData atomic.Bool
}

func (c *sandboxedClientConn) Read(b []byte) (int, error) {
	n, err := c.UnixConn.Read(b)
	if n > 0 {
		c.readData.Store(true)
	}
	if err != nil {
		return n, c.noteSandboxedClient(err)
	}
	return n, nil
}

func (c *sandboxedClientConn) Write(b []byte) (int, error) {
	n, err := c.UnixConn.Write(b)
	if err != nil {
		return n, c.noteSandboxedClient(err)
	}
	return n, nil
}

func (c *sandboxedClientConn) noteSandboxedClient(err error) error {
	if c.noted.Swap(true) {
		return err
	}
	if c.readData.Load() {
		return err
	}
	marked, markErr := peerSelfNoNewPrivs()
	if markErr != nil || !marked {
		return err
	}
	return fmt.Errorf("%w: this process runs inside a sandbox: %w", errSandboxedClient, err)
}
