//go:build unix

package herdr

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBareExecutableDoesNotSearchPath(t *testing.T) {
	local, _ := fakeExecutable(t, "printf local\n")
	other, _ := fakeExecutable(t, "printf other\n")
	t.Chdir(filepath.Dir(local))
	t.Setenv("PATH", filepath.Dir(other))
	out, err := execute(t.Context(), filepath.Base(local), nil)
	if err != nil || string(out) != "local" {
		t.Fatalf("ran %q, want local: %v", out, err)
	}
}

func TestOversizedOutputIsRejected(t *testing.T) {
	t.Parallel()
	binary, _ := fakeExecutable(t, "printf '%070000d' 1\n")
	out, err := execute(t.Context(), binary, nil)
	if err == nil || len(out) > 65536 {
		t.Fatalf("accepted %d bytes: %v", len(out), err)
	}
}

func TestTimeoutStopsDescendants(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "(sleep 1; echo survived > \"$1\") &\nwait\n")
	marker := record + ".child"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := execute(ctx, binary, []string{marker}); err == nil || ctx.Err() == nil {
		t.Fatalf("expected timeout: %v", err)
	}
	waitRecords(t, record, 1)
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived timeout: %v", err)
	}
}

func TestWaitDelayStopsDescendantAfterLeaderExits(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, `exec 3>"$1" 4<"$2"
	(read -r release <&4 && echo survived >&3) &
	`)
	result := openFIFO(t, record+".result", os.O_RDONLY|unix.O_NONBLOCK)
	release := openFIFO(t, record+".release", os.O_RDWR)
	_, err := execute(t.Context(), binary, []string{result.Name(), release.Name()})
	if _, writeErr := release.WriteString("release\n"); writeErr != nil {
		t.Fatal(writeErr)
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("expected inherited stdout timeout: %v", err)
	}
	data, err := readFIFOUntilEOF(t, result)
	if err != nil || len(data) != 0 {
		t.Fatalf("descendant survived inherited stdout timeout: %q, %v", data, err)
	}
}

func openFIFO(t *testing.T, path string, flags int) *os.File {
	t.Helper()
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func readFIFOUntilEOF(t *testing.T, file *os.File) ([]byte, error) {
	t.Helper()
	conn, err := file.SyscallConn()
	if err != nil {
		return nil, err
	}
	var data []byte
	var readErr error
	if err := conn.Control(func(fd uintptr) { data, readErr = drainFD(fdInt32(fd), pollTimeout(t)) }); err != nil {
		return nil, err
	}
	return data, readErr
}

func drainFD(fd int32, timeout int) ([]byte, error) {
	var data []byte
	buf := make([]byte, 512)
	for {
		ready, err := unix.Poll([]unix.PollFd{{Fd: fd, Events: unix.POLLIN}}, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || ready == 0 {
			return data, errors.Join(err, os.ErrDeadlineExceeded)
		}
		n, err := unix.Read(int(fd), buf)
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || n == 0 {
			return data, err
		}
		data = append(data, buf[:n]...)
	}
}

func pollTimeout(t *testing.T) int {
	deadline, ok := t.Deadline()
	if !ok {
		return -1
	}
	return int(max(time.Until(deadline).Milliseconds(), 1))
}

func fdInt32(fd uintptr) int32 {
	if fd > math.MaxInt32 {
		return -1
	}
	return int32(fd)
}
