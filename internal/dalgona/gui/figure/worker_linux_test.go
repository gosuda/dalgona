package figure

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testChildDescriptors = "--test-figure-child-descriptors"

func init() { testChildren[testChildDescriptors] = descriptorChild }

func direntNames(dir int) ([]string, error) {
	var names []string
	buf := make([]byte, 4096)
	for {
		n, err := syscall.ReadDirent(dir, buf)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return names, nil
		}
		_, _, names = syscall.ParseDirent(buf[:n], -1, names)
	}
}

func inheritedDescriptors(dir int, names []string) []string {
	var inherited []string
	for _, name := range names {
		fd, err := strconv.Atoi(name)
		if err != nil || fd == dir {
			continue
		}
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno == 0 && flags&syscall.FD_CLOEXEC != 0 {
			continue
		}
		target, _ := os.Readlink("/proc/self/fd/" + name)
		inherited = append(inherited, fmt.Sprintf("%03d=%s", fd, target))
	}
	return inherited
}

func descriptorChild() int {
	dir, err := syscall.Open("/proc/self/fd", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	names, err := direntNames(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	inherited := inheritedDescriptors(dir, names)
	_ = syscall.Close(dir)
	slices.Sort(inherited)
	pipes := len(inherited) == 3
	for i, entry := range inherited {
		pipes = pipes && strings.HasPrefix(entry, fmt.Sprintf("%03d=pipe:", i))
	}
	if !pipes {
		fmt.Fprintf(os.Stderr, "inherited descriptors %s\n", strings.Join(inherited, " "))
		return 1
	}
	if greet(bufio.NewReader(os.Stdin)) != nil {
		return 2
	}
	time.Sleep(time.Hour)
	return 0
}

func TestWorkerChildHoldsOnlyItsThreePipes(t *testing.T) {
	journal, err := os.Create(t.TempDir() + "/journal")
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, journal.Fd(), syscall.F_SETFD, 0); errno != 0 {
		t.Fatalf("clear close-on-exec on the journal: %v", errno)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w, err := startWorker(executable, []string{testChildDescriptors})
	if err != nil {
		t.Fatal(err)
	}
	defer w.terminate()
	if err := w.handshake(30*time.Second, testFonts().manifest()); err != nil {
		t.Fatalf("child saw more than stdin, stdout, and stderr pipes: %v; %s", err, w.stderr.String())
	}
}
