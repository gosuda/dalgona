package figure

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	testChildGreedy  = "--test-figure-child-greedy"
	greedyChildBytes = 640 << 20
)

func init() { testChildren[testChildGreedy] = greedyChild }

func greedyChild() int {
	in := bufio.NewReader(os.Stdin)
	if greet(in) != nil {
		return 2
	}
	held, err := syscall.Mmap(-1, 0, greedyChildBytes, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON|syscall.MAP_POPULATE)
	if err != nil {
		return 1
	}
	if _, _, err := readFrame(in, requestFrameLimit); err != nil {
		return 2
	}
	time.Sleep(time.Hour)
	runtime.KeepAlive(held)
	return 0
}

func childProcesses(t *testing.T) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	self := strconv.Itoa(os.Getpid())
	var children []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		_, rest, ok := strings.Cut(string(stat), ") ")
		if fields := strings.Fields(rest); ok && len(fields) > 1 && fields[1] == self {
			children = append(children, pid)
		}
	}
	return children
}

func requireNoNewChild(t *testing.T, before []int) {
	t.Helper()
	for _, pid := range childProcesses(t) {
		if !slices.Contains(before, pid) {
			t.Fatalf("renderer process %d is still a live or unreaped child", pid)
		}
	}
}

func TestSupervisorReapsChildPastMemoryThresholdAndRestartsOnce(t *testing.T) {
	before := childProcesses(t)
	s := newTestSupervisor(t, testChildGreedy)
	id, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="greedy"/>`))
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, helloTimeout+10*time.Second)
	if o.Err == nil || o.Err.Code != FailureLimit || !strings.Contains(o.Err.Message, "536870912") {
		t.Fatalf("outcome = %+v, want a limit failure that names the 536870912 byte threshold", o.Err)
	}
	requireNoNewChild(t, before)
	next, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="after"/>`))
	if err != nil {
		t.Fatal(err)
	}
	awaitOutcome(t, s, next, helloTimeout+10*time.Second)
	if got := s.Launches(); got != 2 {
		t.Fatalf("renderer launches = %d, want one restart for the next figure", got)
	}
}

func TestSupervisorLeavesNoChildOrGoroutineAfterKillCrashAndClose(t *testing.T) {
	before, goroutines := childProcesses(t), runtime.NumGoroutine()
	silent, err := NewSupervisor(SupervisorConfig{Fonts: testFonts(), Args: []string{testChildSilent}})
	if err != nil {
		t.Fatal(err)
	}
	NewHub(silent, nil)
	running, _, err := silent.Render(figureRequestOf(KindSVG, `<svg id="hang"/>`))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); silent.Launches() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the renderer did not launch within 10 seconds")
		}
	}
	silent.Cancel(running)
	silent.Close()
	crashing, err := NewSupervisor(SupervisorConfig{Fonts: testFonts(), Args: []string{testChildCrash}})
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := crashing.Render(figureRequestOf(KindSVG, `<svg id="crash"/>`))
	if err != nil {
		t.Fatal(err)
	}
	awaitOutcome(t, crashing, id, helloTimeout+10*time.Second)
	crashing.Close()
	requireNoNewChild(t, before)
	for deadline := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > goroutines; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines remain after the renderers closed, want at most %d", runtime.NumGoroutine(), goroutines)
		}
	}
}
