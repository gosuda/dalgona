//go:build !windows

package runner

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func rerunOnce(t *testing.T, local *Local, dir string, id string, counter string) {
	t.Helper()
	okSpec := ProcessSpec{ID: id, Argv: []string{"sh", "-c", "printf x >> \"$1\"", "_", counter}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}
	retryErr := local.Start(t.Context(), okSpec)
	if retryErr != nil {
		t.Fatal(retryErr)
	}
	state := waitForExit(t, local, id)
	if state.Exit == nil || state.Exit.Code != 0 {
		t.Fatalf("second Start exit = %+v", state.Exit)
	}
	data, readErr := os.ReadFile(counter)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "x" {
		t.Fatalf("command ran %q, want %q", string(data), "x")
	}
}

func TestLocal_failedStartCleansRunDirectory(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	id := "cleanup-failure"
	runDir := filepath.Join(dir, "runs", id)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "marker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeRunDir(runDir)
	if _, statErr := os.Stat(runDir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("run directory remains after failed Start")
	}
	failSpec := ProcessSpec{ID: id, Argv: []string{"sh", "-c", "echo hi"}, Dir: filepath.Join(dir, "missing-workdir"), Sandbox: Sandbox{Mode: SandboxOff}}
	startErr := local.Start(t.Context(), failSpec)
	if startErr == nil {
		t.Fatal("failed Start returned nil")
	}
	if _, statErr := os.Stat(runDir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("run directory remains after failed Start")
	}
	counter := filepath.Join(dir, "count")
	rerunOnce(t, local, dir, id, counter)
}

var errTestSpawnFailure = errors.New("runner: test spawn failure")

func TestLocal_spawnFailureKillsCommand(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	id := "spawn-failure"
	runDir := filepath.Join(dir, "runs", id)
	gate := newShimGate(t, "group")
	var target int
	oldWriteSpawnPID := writeSpawnPIDFunc
	writeSpawnPIDFunc = func(d string, _ int) error {
		gate.await(t)
		group, err := readProcessGroup(d)
		if err != nil {
			t.Fatal(err)
		}
		target = group
		gate.release()
		return errTestSpawnFailure
	}
	defer func() { writeSpawnPIDFunc = oldWriteSpawnPID }()
	t.Cleanup(func() {
		if target > 0 {
			_ = signalProcess(0, target, SignalKill)
		}
	})
	spec := ProcessSpec{ID: id, Argv: []string{"sleep", "30"}, Dir: dir, Env: gate.env(nil), Sandbox: Sandbox{Mode: SandboxOff}}
	if err := local.Start(t.Context(), spec); !errors.Is(err, errTestSpawnFailure) {
		t.Fatalf("Start error = %v, want test spawn failure", err)
	}
	if !processGroupStopped(target) {
		t.Fatalf("process group %d outlived the failed start", target)
	}
	if _, err := os.Stat(runDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("run directory remains after failed Start")
	}
	writeSpawnPIDFunc = oldWriteSpawnPID
	counter := filepath.Join(dir, "count")
	rerunOnce(t, local, dir, id, counter)
}

func TestLocal_unconfirmedStopKeepsRunDirectory(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	id := "kept-run"
	runDir := filepath.Join(dir, "runs", id)
	gate := newShimGate(t, "group")
	counter := filepath.Join(dir, "count")
	spec := ProcessSpec{ID: id, Argv: []string{"sh", "-c", "printf x >> \"$1\"; sleep 30", "_", counter}, Dir: dir, Env: gate.env(nil), Sandbox: Sandbox{Mode: SandboxOff}}
	startWithUnreadableGroup(t, local, spec, gate)
	if _, err := os.Stat(filepath.Join(runDir, "aborted")); err != nil {
		t.Fatalf("abort marker: %v", err)
	}
	_ = os.Remove(counter)
	retryErr := local.Start(t.Context(), spec)
	wantRetry := "runner: start kept-run: run directory kept after unconfirmed stop: " + runDir
	if retryErr == nil || retryErr.Error() != wantRetry {
		t.Fatalf("retry Start error = %v, want %q", retryErr, wantRetry)
	}
	if _, statErr := os.Stat(counter); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("retry Start ran the command again: %v", statErr)
	}
	state, err := local.Read(t.Context(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if state.Exit != nil || state.Alive {
		t.Fatalf("kept run state = %+v, want no exit and not alive", state)
	}
}

func startWithUnreadableGroup(t *testing.T, local *Local, spec ProcessSpec, gate *shimGate) {
	t.Helper()
	var target int
	oldWriteSpawnPID := writeSpawnPIDFunc
	writeSpawnPIDFunc = func(d string, _ int) error {
		gate.await(t)
		group, err := readProcessGroup(d)
		if err != nil {
			t.Fatal(err)
		}
		target = group
		writeRunFile(t, filepath.Join(d, "pgid"), "unreadable\n")
		gate.release()
		return errTestSpawnFailure
	}
	defer func() { writeSpawnPIDFunc = oldWriteSpawnPID }()
	t.Cleanup(func() {
		if target > 0 {
			_ = signalProcess(0, target, SignalKill)
		}
	})
	if err := local.Start(t.Context(), spec); !errors.Is(err, errTestSpawnFailure) {
		t.Fatalf("Start error = %v, want test spawn failure", err)
	}
}

func requireKeptRead(t *testing.T, local *Local, id string) {
	t.Helper()
	state, err := local.Read(t.Context(), id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if string(state.Data) != "ored" || state.Next != 6 {
		t.Fatalf("%s: data = %q next = %d, want %q and 6", id, state.Data, state.Next, "ored")
	}
	if state.Exit != nil || state.Alive {
		t.Fatalf("%s: state = %+v, want no exit and not alive", id, state)
	}
	if want := filepath.Join(local.dir, id, "out"); state.Path != want {
		t.Fatalf("%s: path = %q, want %q", id, state.Path, want)
	}
}

func TestLocal_readKeptRunReportsStoredBytesOnly(t *testing.T) {
	local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
	self := os.Getpid()
	livePID := strconv.Itoa(self) + " " + processStartTime(self) + "\n"
	keptRun := func(id string) string {
		t.Helper()
		runDir := filepath.Join(local.dir, id)
		if err := os.Mkdir(runDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeRunFile(t, filepath.Join(runDir, "out"), "stored")
		writeRunFile(t, filepath.Join(runDir, "pid"), livePID)
		return runDir
	}
	live := keptRun("live")
	before, err := local.Read(t.Context(), "live", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !before.Alive {
		t.Fatalf("fixture pid is not alive before the abort marker: %+v", before)
	}
	writeRunFile(t, filepath.Join(live, "aborted"), "unconfirmed stop\n")
	exited := keptRun("exited")
	writeRunExit(t, exited)
	writeRunFile(t, filepath.Join(exited, "aborted"), "unconfirmed stop\n")
	requireKeptRead(t, local, "live")
	requireKeptRead(t, local, "exited")
}

func TestSpawnNeverStarted(t *testing.T) {
	dir := t.TempDir()
	makeRunDir := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	checkSpawnNeverStarted(t, makeRunDir("empty"), true)
	withPid := makeRunDir("pid")
	writeRunFile(t, filepath.Join(withPid, "pid"), "123 456\n")
	checkSpawnNeverStarted(t, withPid, false)
	withExit := makeRunDir("exit")
	writeRunExit(t, withExit)
	checkSpawnNeverStarted(t, withExit, true)
	withBoth := makeRunDir("both")
	writeRunFile(t, filepath.Join(withBoth, "pid"), "123 456\n")
	writeRunExit(t, withBoth)
	checkSpawnNeverStarted(t, withBoth, true)
}

func checkSpawnNeverStarted(t *testing.T, runDir string, want bool) {
	t.Helper()
	if got := spawnNeverStarted(runDir); got != want {
		t.Fatalf("spawnNeverStarted = %v, want %v", got, want)
	}
}

func writeRunFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeRunExit(t *testing.T, runDir string) {
	t.Helper()
	if err := writeExit(filepath.Join(runDir, "exit"), Exit{Code: 1, EndedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}
