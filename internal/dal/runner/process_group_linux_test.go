//go:build linux

package runner

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProcessGroupDrainedZombieOnly(t *testing.T) {
	cmd := exec.Command("true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	var exited unix.Siginfo
	if err := unix.Waitid(unix.P_PID, pgid, &exited, unix.WEXITED|unix.WNOWAIT, nil); err != nil {
		t.Fatalf("wait for zombie child = %v, want nil", err)
	}
	if processGroupGone(pgid) {
		t.Fatal("processGroupGone zombie-only group = true, want false")
	}
	if !processGroupDrained(pgid) {
		t.Fatal("processGroupDrained zombie-only group = false, want true")
	}
	if waitErr := cmd.Wait(); waitErr != nil {
		t.Fatalf("zombie reap = %v, want nil", waitErr)
	}
	if !processGroupGone(pgid) {
		t.Fatal("processGroupGone reaped group = false, want true")
	}
}

func TestProcessGroupDrainedLiveGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "echo ready; exec sleep 30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	ready, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if ready != "ready\n" {
		t.Fatalf("child said %q, want ready", ready)
	}
	if processGroupStopped(pgid) {
		t.Fatal("processGroupStopped live group = true, want false")
	}
	if processGroupDrained(pgid) {
		t.Fatal("processGroupDrained live group = true, want false")
	}
}

func TestLocal_killsEscapedDescendantsAndReaps(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	outsider := exec.Command("sleep", "300")
	outsider.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := outsider.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = outsider.Process.Kill()
		_ = outsider.Wait()
	})
	t.Run("setsid-pipe-holder-on-exit", func(t *testing.T) {
		runEscapedExitCase(t, local, dir)
	})
	t.Run("setsid-term-ignored-canceled", func(t *testing.T) {
		runEscapedCancelCase(t, local, dir)
	})
	t.Run("setpgid-env-cleared", func(t *testing.T) {
		runSetpgidClearedEnvCase(t, local, dir)
	})
	t.Run("setsid-reopened-local", func(t *testing.T) {
		runEscapedReopenCase(t, dir)
	})
	t.Run("setsid-abort-spawn", func(t *testing.T) {
		runEscapedAbortSpawnCase(t, local, dir)
	})
	if !processIsAlive(outsider.Process.Pid) {
		t.Fatal("unrelated setsid process was killed")
	}
}

func runEscapedExitCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" &`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-exit",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	state := waitForBoundedExit(t, local, "esc-exit", descendantExitBound)
	if state.Exit.Code != 0 {
		t.Fatalf("exit = %+v, want 0", state.Exit)
	}
	pid := readTestPID(t, pidFile)
	requireProcGone(t, pid)
}

func runEscapedCancelCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'trap "" TERM; echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" & sleep 300`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-cancel",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := local.Signal(t.Context(), "esc-cancel", SignalTerm); err != nil {
		t.Fatal(err)
	}
	if err := local.Signal(t.Context(), "esc-cancel", SignalKill); err != nil {
		t.Fatal(err)
	}
	state := waitForBoundedExit(t, local, "esc-cancel", descendantExitBound)
	if state.Exit.Code == 0 {
		t.Fatalf("exit = %+v, want nonzero signal exit", state.Exit)
	}
	requireProcGone(t, pid)
}

func runSetpgidClearedEnvCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `set -m; env -i sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-setpgid",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := local.Signal(t.Context(), "esc-setpgid", SignalTerm); err != nil {
		t.Fatal(err)
	}
	state := waitForBoundedExit(t, local, "esc-setpgid", descendantExitBound)
	if state.Exit.Code == 0 {
		t.Fatalf("exit = %+v, want nonzero exit", state.Exit)
	}
	requireProcGone(t, pid)
}

func runEscapedReopenCase(t *testing.T, dir string) {
	t.Helper()
	runsDir := filepath.Join(t.TempDir(), "runs")
	first := newTestLocal(t, runsDir)
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	startTestProcess(t, first, ProcessSpec{
		ID:      "esc-reopen",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestLocal(t, runsDir)
	defer func() { _ = reopened.Close() }()
	if err := reopened.Signal(t.Context(), "esc-reopen", SignalKill); err != nil {
		t.Fatal(err)
	}
	waitForBoundedExit(t, reopened, "esc-reopen", descendantExitBound)
	requireProcGone(t, pid)
}

func runEscapedAbortSpawnCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	id := "esc-abort"
	runDir := filepath.Join(local.dir, id)
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	gate := newShimGate(t, "group")
	oldWriteSpawnPID := writeSpawnPIDFunc
	writeSpawnPIDFunc = func(_ string, _ int) error {
		gate.await(t)
		waitForReadyFile(t, ready)
		gate.release()
		return errTestSpawnFailure
	}
	t.Cleanup(func() { writeSpawnPIDFunc = oldWriteSpawnPID })
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	spec := ProcessSpec{
		ID:      id,
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Env:     gate.env(nil),
		Sandbox: Sandbox{Mode: SandboxOff},
	}
	if err := local.Start(t.Context(), spec); !errors.Is(err, errTestSpawnFailure) {
		t.Fatalf("Start error = %v, want test spawn failure", err)
	}
	pid := readTestPID(t, pidFile)
	requireProcGone(t, pid)
	if _, err := os.Stat(runDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("run directory remains after abortSpawn: %v", err)
	}
}

func waitForReadyFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readTestPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("read pid from %s: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireProcGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			env, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("descendant pid %d still present in /proc (stat=%q err=%v envHasRunID=%v)", pid, strings.TrimSpace(string(stat)), err, strings.Contains(string(env), runIDEnvironment+"="))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
