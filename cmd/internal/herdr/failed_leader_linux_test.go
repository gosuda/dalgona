package herdr

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestFailedLeaderStopsChildHoldingStdout(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "sleep 30 &\necho $! > \"$1\"\nexit 1\n")
	start := time.Now()
	_, runErr := execute(t.Context(), binary, []string{record + ".pid"})
	elapsed := time.Since(start)
	data, err := os.ReadFile(record + ".pid")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	requireChildExit(t, pid)
	if exit, ok := errors.AsType[*exec.ExitError](runErr); !ok || exit.ExitCode() != 1 {
		t.Fatalf("lost leader exit status 1: %v", runErr)
	}
	if elapsed > callLimit {
		t.Fatalf("failed report held for %v", elapsed)
	}
}

func requireChildExit(t *testing.T, pid int) {
	t.Helper()
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if fd < 0 || fd > math.MaxInt32 {
		t.Errorf("pidfd %d outside poll range", fd)
		return
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	if n, pollErr := unix.Poll(fds, 500); pollErr != nil || n == 0 {
		_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
		t.Fatalf("child %d survived failed leader and stdout drain: %v", pid, pollErr)
	}
}
