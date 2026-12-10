package llmstub

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const liveJustStub = `#!/bin/sh
printf '%s\n' "$*" >> "$LIVE_JUST_LOG"
case "$*" in *live-up-*) exit "$LIVE_UP_STATUS" ;; esac
`

func runLiveShell(t *testing.T, env []string, script string, args ...string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the live recipes use Bash on Unix")
	}
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{"-eu", "-c", "source live-workspace.sh\n" + script, "live"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("run %q: %v, %s", script, err, out)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func stubJust(t *testing.T, liveUpStatus int) (env []string, calls func() string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "just"), []byte(liveJustStub), 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls")
	env = []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "LIVE_JUST_LOG=" + log, "LIVE_UP_STATUS=" + strconv.Itoa(liveUpStatus)}
	return env, func() string {
		raw, err := os.ReadFile(log)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return string(raw)
	}
}

func writePID(t *testing.T, root, name string, pid int) string {
	t.Helper()
	path := filepath.Join(root, name+".pid")
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startLiveProcess(t *testing.T, root, program string, args ...string) *exec.Cmd {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the stop guard reads /proc/<pid>/cmdline")
	}
	path, err := exec.LookPath(program)
	if err != nil {
		t.Fatal(err)
	}
	if root != "" {
		link := filepath.Join(root, "bin", program)
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		path = link
	}
	return exec.CommandContext(t.Context(), path, args...)
}

func endLiveProcess(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	return cmd.ProcessState.String()
}

func startLiveWorkspace(t *testing.T, root, product string, wantRefusal bool) {
	t.Helper()
	out, status := runLiveShell(t, nil, `prepare_live_workspace "$1" "$2"
finish_live_start 0 "$1" "$2"`, root, product)
	if wantRefusal {
		if status == 0 || !strings.Contains(out, "cannot reset") {
			t.Fatalf("start in %s: status %d, %s; want workspace refusal", root, status, out)
		}
	} else if status != 0 {
		t.Fatalf("start in %s: status %d, %s", root, status, out)
	}
}

func TestLiveWorkspacePreservesUnmarkedDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	note := filepath.Join(root, "notes")
	if err := os.WriteFile(note, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	startLiveWorkspace(t, root, "dal", true)
	if got, err := os.ReadFile(note); err != nil || string(got) != "keep" {
		t.Fatalf("read existing notes: %q, %v", got, err)
	}
}

func TestLiveWorkspaceResetsOnlyItsOwnDirectory(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "live", "workspace")
	startLiveWorkspace(t, root, "dal", false)
	note := filepath.Join(root, "first-run")
	if err := os.WriteFile(note, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	startLiveWorkspace(t, link+"/", "dal", true)
	startLiveWorkspace(t, root, "dalgona", true)
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("first run's files after refused starts: %v", err)
	}
	startLiveWorkspace(t, root, "dal", false)
	if _, err := os.Stat(note); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("first run's files after restart: %v", err)
	}
}

func TestLivePIDRunningRecognizesAnUnreapedExit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the live recipes use Bash on Unix")
	}
	child := exec.CommandContext(t.Context(), "true")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := child.Wait(); err != nil {
			t.Error(err)
		}
	}()
	const check = `source live-workspace.sh
live_pid_running "$PPID" || exit 1
for _ in {1..50}; do
    live_pid_running "$1" || exit 0
    sleep 0.02
done
exit 1`
	if err := exec.CommandContext(t.Context(), "bash", "-eu", "-c", check, "live-pid", strconv.Itoa(child.Process.Pid)).Run(); err != nil {
		t.Fatalf("expected the parent to be running and the exited child to be stopped: %v", err)
	}
}

func TestLiveWorkspaceRefusesAStackInUse(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "workspace")
	startLiveWorkspace(t, root, "dal", false)
	note := filepath.Join(root, "first-run")
	if err := os.WriteFile(note, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writePID(t, root, "llmstub", os.Getpid())
	out, status := runLiveShell(t, nil, `prepare_live_workspace "$1" dal`, root)
	if want := "live-up-dal: " + root + " is in use. Run just live-down-dal.\n"; status != 1 || out != want {
		t.Fatalf("start over a running stack: status %d, output %q; want status 1 and %q", status, out, want)
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("the running stack's files after the refused start: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, ".live-dal")); err != nil || !info.IsDir() {
		t.Fatalf("the marker after the refused start: %v", err)
	}
}

func TestLiveStartFailureStopsItsServices(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writePID(t, root, "llmstub", os.Getpid())
	env, calls := stubJust(t, 0)
	out, status := runLiveShell(t, env, `finish_live_start 7 "$1" dal`, root)
	if status != 7 {
		t.Fatalf("failed start: status %d, output %q; want the start's status 7", status, out)
	}
	if want := "--set live_root_dal " + root + " live-down-dal\n"; calls() != want {
		t.Fatalf("just calls after a failed start = %q, want %q", calls(), want)
	}
	if info, err := os.Stat(filepath.Join(root, ".live-dal")); err != nil || !info.IsDir() {
		t.Fatalf("the marker after a failed start: %v", err)
	}
}

func TestLiveStartFailureWithoutServicesStopsNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	env, calls := stubJust(t, 0)
	out, status := runLiveShell(t, env, `finish_live_start 7 "$1" dal`, root)
	if status != 7 || calls() != "" {
		t.Fatalf("failed start with no pid file: status %d, output %q, just calls %q; want status 7 and no call", status, out, calls())
	}
}

func TestLiveCheckLeavesARefusedStartAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	env, calls := stubJust(t, 1)
	out, status := runLiveShell(t, env, `start_live_check "$1" dal || exit $?
echo started`, root)
	if status != 1 || out != "" {
		t.Fatalf("check over a refused start: status %d, output %q; want status 1 and no output", status, out)
	}
	if want := "--set live_root_dal " + root + " live-up-dal\n"; calls() != want {
		t.Fatalf("just calls after a refused start = %q, want %q", calls(), want)
	}
}

func TestLiveCheckStopsTheStackItStarted(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	env, calls := stubJust(t, 0)
	out, status := runLiveShell(t, env, `start_live_check "$1" dal
echo started
exit 3`, root)
	if status != 3 || out != "started\n" {
		t.Fatalf("check after a start: status %d, output %q; want status 3 and started", status, out)
	}
	want := "--set live_root_dal " + root + " live-up-dal\n--set live_root_dal " + root + " live-down-dal\n"
	if calls() != want {
		t.Fatalf("just calls after a start = %q, want %q", calls(), want)
	}
}

func TestLiveDownSignalsOnlyProcessesFromItsWorkspace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	own := startLiveProcess(t, root, "sleep", "60")
	other := startLiveProcess(t, "", "sleep", "60")
	for _, cmd := range []*exec.Cmd{own, other} {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	ownPID := writePID(t, root, "llmstub", own.Process.Pid)
	otherPID := writePID(t, root, "web", other.Process.Pid)
	out, status := runLiveShell(t, nil, `stop_live_pids dalgona "$1" web daemon llmstub`, root)
	otherState, ownState := endLiveProcess(t, other), endLiveProcess(t, own)
	if status != 0 || out != "" {
		t.Fatalf("stop: status %d, output %q; want status 0 and no output", status, out)
	}
	if ownState != "signal: terminated" {
		t.Fatalf("the workspace process ended with %q, want signal: terminated", ownState)
	}
	if otherState != "signal: killed" {
		t.Fatalf("the process outside the workspace ended with %q, want only this test's signal: killed", otherState)
	}
	for _, path := range []string{ownPID, otherPID} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("pid file %s after the stop: %v", path, err)
		}
	}
}

func TestLiveDownReportsAProcessThatStillRuns(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	held := startLiveProcess(t, root, "bash", "-c", `trap "" TERM; echo ready; while :; do sleep 1; done`)
	ready, err := held.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := held.Start(); err != nil {
		t.Fatal(err)
	}
	defer endLiveProcess(t, held)
	if line, err := bufio.NewReader(ready).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("the held process printed %q, %v", line, err)
	}
	pidFile := writePID(t, root, "llmstub", held.Process.Pid)
	begin := time.Now()
	out, status := runLiveShell(t, nil, `stop_live_pids dal "$1" llmstub`, root)
	waited := time.Since(begin)
	want := "live-down-dal: llmstub pid " + strconv.Itoa(held.Process.Pid) + " still running after 6 s\n"
	if status != 1 || out != want {
		t.Fatalf("stop of a process that ignores SIGTERM: status %d, output %q; want status 1 and %q", status, out, want)
	}
	if waited < 6*time.Second {
		t.Fatalf("stop waited %v for the process, want at least 6 s", waited)
	}
	if _, err := os.Stat(pidFile); err != nil {
		t.Fatalf("the pid file of the process that still runs: %v", err)
	}
}
