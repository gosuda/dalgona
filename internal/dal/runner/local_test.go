//go:build !windows

package runner

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLocal_survivesReopen(t *testing.T) {
	dir := t.TempDir()
	local, err := NewLocal(filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	startTestProcess(t, local, ProcessSpec{ID: "survival", Argv: []string{"sh", "-c", "sleep 2; echo done"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	if closeErr := local.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	reopened, err := NewLocal(filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	state := waitForExit(t, reopened, "survival")
	if state.Exit.Code != 0 || state.Alive || !strings.Contains(string(state.Data), "done") {
		t.Fatalf("unexpected recovered state: %+v", state)
	}
}

func TestLocal_startIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	counter := filepath.Join(dir, "count")
	spec := ProcessSpec{ID: "same", Argv: []string{"sh", "-c", `printf x >> "$1"`, "_", counter}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}
	startTestProcess(t, local, spec)
	if err := local.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	waitForExit(t, local, "same")
	data, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte("x")) {
		t.Fatalf("command ran %d times", len(data))
	}
}

func TestLimitedWriter_cap(t *testing.T) {
	previous := outputLimit
	outputLimit = 64
	t.Cleanup(func() { outputLimit = previous })
	var out bytes.Buffer
	writer := &limitedWriter{w: &out, limit: outputLimit}
	chunk := bytes.Repeat([]byte("0123456789abcdef"), 4)
	for range 128 {
		n, err := writer.Write(chunk)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(chunk) {
			t.Fatalf("Write returned %d, want %d", n, len(chunk))
		}
	}
	data := out.Bytes()
	notice := "\n[dalgona: output beyond 1 GiB discarded]\n"
	if len(data) != 64+len(notice) {
		t.Fatalf("output length = %d, want %d", len(data), 64+len(notice))
	}
	if !bytes.Equal(data[:64], bytes.Repeat([]byte("0123456789abcdef"), 4)) {
		t.Fatal("output prefix differs from command output")
	}
	if bytes.Count(data, []byte("[dalgona: output beyond 1 GiB discarded]")) != 1 {
		t.Fatal("cap notice count differs from one")
	}
	for _, total := range []int{63, 64, 65, 80} {
		requireLimitedWriterPartial(t, total)
	}
}

func requireLimitedWriterPartial(t *testing.T, total int) {
	t.Helper()
	var partial bytes.Buffer
	writer := &limitedWriter{w: &partial, limit: 64}
	payload := bytes.Repeat([]byte("x"), total)
	for offset := 0; offset < total; {
		end := min(offset+40, total)
		n, err := writer.Write(payload[offset:end])
		if err != nil || n != end-offset {
			t.Fatalf("total %d Write = %d, %v", total, n, err)
		}
		offset = end
	}
	want := string(payload[:min(total, 64)])
	if total > 64 {
		want += "\n[dalgona: output beyond 1 GiB discarded]\n"
	}
	if partial.String() != want {
		t.Fatalf("total %d output = %q, want %q", total, partial.String(), want)
	}
}

func TestLocal_environmentDefaults(t *testing.T) {
	for _, mode := range []SandboxMode{SandboxOff, SandboxWorkspaceWrite} {
		t.Run(string(mode), func(t *testing.T) {
			requireEnvironmentDefaults(t, mode)
		})
	}
}

func requireEnvironmentDefaults(t *testing.T, mode SandboxMode) {
	t.Helper()
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	path := os.Getenv("PATH")
	env := []string{
		"PATH=" + path, "HOME=" + dir, "CI=custom", "PAGER=less",
		"DALGONA_RUN_ID=caller-spoofed",
		"DALGONA_SHIM_TEST_PAUSE=never:" + filepath.Join(dir, "gate"),
	}
	startTestProcess(t, local, ProcessSpec{ID: "env", Argv: []string{"env"}, Dir: dir, Env: env, Sandbox: Sandbox{Mode: mode, WritableRoots: []string{dir}}})
	state := waitForExit(t, local, "env")
	got := parseEnvironmentLines(state.Data)
	wantRunID := readRunID(filepath.Join(dir, "runs", "env"))
	if got[runIDEnvironment] == "" || got[runIDEnvironment] == "caller-spoofed" || got[runIDEnvironment] != wantRunID {
		t.Fatalf("command DALGONA_RUN_ID = %q, want %q", got[runIDEnvironment], wantRunID)
	}
	delete(got, runIDEnvironment)
	want := map[string]string{
		"PATH": path, "HOME": dir, "CI": "custom", "PAGER": "less",
		"AI_AGENT": "dalgona", "DEBIAN_FRONTEND": "noninteractive", "GIT_TERMINAL_PROMPT": "0",
		"GIT_EDITOR": ":", "GIT_SEQUENCE_EDITOR": ":", "GIT_MERGE_AUTOEDIT": "no",
		"GIT_PAGER": "cat", "EDITOR": ":", "npm_config_yes": "true", "PIP_NO_INPUT": "1",
	}
	if mode == SandboxWorkspaceWrite {
		compiled, err := CompilePolicy(PolicyInput{Mode: mode, Cwd: dir, ExtraRoots: []string{dir}, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range compiled.EnvOverrides {
			key, val, _ := strings.Cut(item, "=")
			want[key] = val
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("command environment = %v, want %v", got, want)
	}
}

func parseEnvironmentLines(data []byte) map[string]string {
	got := map[string]string{}
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			got[key] = value
		}
	}
	return got
}

func TestLocal_environmentDefaultsKeepCallerAgent(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	env := []string{"PATH=" + os.Getenv("PATH"), "AI_AGENT=custom"}
	startTestProcess(t, local, ProcessSpec{ID: "env-own", Argv: []string{"sh", "-c", `printf '%s\n' "$AI_AGENT"`}, Dir: dir, Env: env, Sandbox: Sandbox{Mode: SandboxOff}})
	state := waitForExit(t, local, "env-own")
	if got := strings.TrimSpace(string(state.Data)); got != "custom" {
		t.Fatalf("AI_AGENT = %q, want custom", got)
	}
}

func TestLocal_killsDescendantsOnLeaderExit(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	outsider := exec.Command("sleep", "300")
	outsider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := outsider.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = outsider.Process.Kill()
		_ = outsider.Wait()
	})
	rows := []descendantRow{
		{name: "pipe-holder", script: `sleep 300 & echo $!`, code: 0},
		{name: "devnull", script: `sleep 300 >/dev/null 2>&1 & echo $!`, code: 0},
		{name: "term-ignored", script: descendantReadyScript(":"), code: 0, minElapsed: groupExitSettle, fate: termFateSurvives},
		{name: "term-default", script: descendantReadyScript("exit 0"), code: 0, fate: termFateExits},
		{name: "nonzero-leader", script: `sleep 300 >/dev/null 2>&1 & echo $!; exit 7`, code: 7},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			runDescendantRow(t, local, dir, row)
		})
	}
	t.Run("clean-exit", func(t *testing.T) {
		runDescendantCleanExit(t, local, dir)
	})
	t.Run("canceled-leader", func(t *testing.T) {
		runDescendantCanceledLeader(t, local, dir)
	})
	t.Run("setup-failure", func(t *testing.T) {
		runDescendantSetupFailure(t, local, dir)
	})
	if !processIsAlive(outsider.Process.Pid) {
		t.Fatal("an unrelated process group was killed")
	}
}

type termFate int

const (
	termFateUnobserved termFate = iota
	termFateExits
	termFateSurvives
)

const (
	descendantExitBound = 60 * time.Second
	cleanExitAttempts   = 5
)

type descendantRow struct {
	name       string
	script     string
	code       int
	minElapsed time.Duration
	fate       termFate
}

func descendantReadyScript(termAction string) string {
	return `( trap 'printf T >> "$2"; ` + termAction + `' TERM; : > "$1"; while :; do printf . >> "$2"; sleep 0.05; done ) >/dev/null 2>&1 & pid=$!; n=0; ` +
		`while [ ! -e "$1" ] && [ "$n" -lt 500 ]; do sleep 0.02; n=$((n+1)); done; ` +
		`[ -e "$1" ] || exit 9; echo $pid`
}

func runDescendantRow(t *testing.T, local *Local, dir string, row descendantRow) {
	t.Helper()
	scratch := t.TempDir()
	ready := filepath.Join(scratch, "ready")
	record := filepath.Join(scratch, "record")
	started := time.Now()
	startTestProcess(t, local, ProcessSpec{ID: "desc-" + row.name, Argv: []string{"sh", "-c", row.script, "_", ready, record}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	state := waitForBoundedExit(t, local, "desc-"+row.name, descendantExitBound)
	elapsed := time.Since(started)
	if state.Exit.Code != row.code {
		t.Fatalf("exit = %+v, want code %d", state.Exit, row.code)
	}
	pid, err := descendantPID(state.Data)
	if err != nil {
		t.Fatalf("parse descendant pid: %v", err)
	}
	if !descendantStopped(pid) {
		t.Fatalf("descendant %d survived the leader exit", pid)
	}
	if elapsed < row.minElapsed {
		t.Fatalf("row finished in %s, want at least %s", elapsed, row.minElapsed)
	}
	requireTermFate(t, record, row.fate)
}

func requireTermFate(t *testing.T, path string, fate termFate) {
	t.Helper()
	if fate == termFateUnobserved {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read descendant record: %v", err)
	}
	record := string(data)
	if marks := strings.Count(record, "T"); marks != 1 {
		t.Fatalf("descendant record %q holds %d TERM marks, want 1", record, marks)
	}
	survived := !strings.HasSuffix(record, "T")
	if want := fate == termFateSurvives; survived != want {
		t.Fatalf("descendant record %q: survived TERM = %v, want %v", record, survived, want)
	}
}

func runDescendantCleanExit(t *testing.T, local *Local, dir string) {
	t.Helper()
	for attempt := range cleanExitAttempts {
		id := "desc-clean-" + strconv.Itoa(attempt)
		started := time.Now()
		startTestProcess(t, local, ProcessSpec{ID: id, Argv: []string{"sh", "-c", "true"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
		state := waitForBoundedExit(t, local, id, descendantExitBound)
		if state.Exit.Code != 0 {
			t.Fatalf("exit = %+v, want code 0", state.Exit)
		}
		if time.Since(started) < groupExitSettle {
			return
		}
	}
	t.Fatalf("clean exit took at least %s in each of %d runs", groupExitSettle, cleanExitAttempts)
}

func runDescendantCanceledLeader(t *testing.T, local *Local, dir string) {
	t.Helper()
	id := "desc-cancel"
	startTestProcess(t, local, ProcessSpec{ID: id, Argv: []string{"sh", "-c", `sleep 300 >/dev/null 2>&1 & echo $!; sleep 300`}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	data := waitForBoundedOutput(t, local, id, descendantExitBound)
	if err := local.Signal(t.Context(), id, SignalTerm); err != nil {
		t.Fatal(err)
	}
	state := waitForBoundedExit(t, local, id, descendantExitBound)
	if state.Exit.Code == 0 || state.Exit.Signal == "" {
		t.Fatalf("canceled exit = %+v, want a signal", state.Exit)
	}
	pid, err := descendantPID(data)
	if err != nil {
		t.Fatalf("parse descendant pid: %v", err)
	}
	if !descendantStopped(pid) {
		t.Fatalf("descendant %d survived the cancel", pid)
	}
}

func runDescendantSetupFailure(t *testing.T, local *Local, dir string) {
	t.Helper()
	startTestProcess(t, local, ProcessSpec{ID: "desc-setup", Argv: []string{"dalgona-missing-command-for-test"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	state := waitForBoundedExit(t, local, "desc-setup", descendantExitBound)
	if state.Exit.Code != 1 {
		t.Fatalf("setup failure exit = %+v, want code 1", state.Exit)
	}
}

func waitForBoundedExit(t *testing.T, local *Local, id string, limit time.Duration) Output {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		state, err := local.Read(context.Background(), id, 0)
		if err == nil && state.Exit != nil {
			return state
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s did not exit within %s", id, limit)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForBoundedOutput(t *testing.T, local *Local, id string, limit time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		state, err := local.Read(context.Background(), id, 0)
		if err == nil && len(state.Data) > 0 {
			return state.Data
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s produced no output within %s", id, limit)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func descendantPID(data []byte) (int, error) {
	first, _, _ := strings.Cut(string(data), "\n")
	return strconv.Atoi(strings.TrimSpace(first))
}

func descendantStopped(pid int) bool {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return true
		}
		idx := bytes.LastIndexByte(data, ')')
		if idx < 0 || idx+2 >= len(data) {
			return false
		}
		return data[idx+2] == 'Z'
	}
	return syscall.Kill(pid, 0) != nil
}

func TestLocal_resolvesSelf(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	startTestProcess(t, local, ProcessSpec{ID: "self", Argv: []string{"@self", "__self-test"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	state := waitForExit(t, local, "self")
	want := "/proc/self/exe"
	if runtime.GOOS != "linux" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		want = executable
	}
	if strings.TrimSpace(string(state.Data)) != want {
		t.Fatalf("@self output = %q, want %q", state.Data, want)
	}
}

func TestLocal_rejectsMismatchedProcessIdentity(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	gate := startGatedProcess(t, local, ProcessSpec{ID: "identity", Argv: []string{"sleep", "30"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}, "start")
	gate.await(t)
	if !aliveState(t, local, "identity") {
		t.Fatal("process reported dead before its identity was changed")
	}
	path := filepath.Join(dir, "runs", "identity", "pid")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(original))
	if len(fields) != 2 || fields[1] == "" {
		t.Fatalf("pid record = %q", original)
	}
	if writeErr := os.WriteFile(path, []byte(fields[0]+" 0\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if aliveState(t, local, "identity") {
		t.Fatal("mismatched process start time reported alive")
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	gate.release()
}

func aliveState(t *testing.T, local *Local, id string) bool {
	t.Helper()
	state, err := local.Read(t.Context(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return state.Alive
}

func TestWriteSpawnPID_rejectsUnavailableStartTime(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeSpawnPID(runDir, 1<<30); err == nil {
		t.Fatal("writeSpawnPID succeeded with an unavailable process start time")
	}
	if _, err := os.Stat(filepath.Join(runDir, "pid")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pid file state = %v, want absent", err)
	}
}

func TestLocal_signalPreservesExitRecord(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	gate := startGatedProcess(t, local, ProcessSpec{ID: "signal", Argv: []string{"sleep", "30"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}, "group")
	gate.await(t)
	if err := local.Signal(t.Context(), "signal", SignalTerm); err != nil {
		t.Fatal(err)
	}
	gate.release()
	state := waitForExit(t, local, "signal")
	if state.Exit.Code == 0 || state.Exit.Signal == "" {
		t.Fatalf("signaled exit = %+v", state.Exit)
	}
}

func TestLocal_signalBeforePIDPreventsStart(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	gate := startGatedProcess(t, local, ProcessSpec{ID: "early", Argv: []string{"sh", "-c", "touch started; sleep 30"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}, "pid")
	gate.await(t)
	runDir := filepath.Join(dir, "runs", "early")
	if _, err := os.Stat(filepath.Join(runDir, "pid")); err != nil {
		t.Fatalf("parent did not write pid before the signal: %v", err)
	}
	if err := local.Signal(t.Context(), "early", SignalTerm); err != nil {
		t.Fatal(err)
	}
	gate.release()
	state := waitForExit(t, local, "early")
	if state.Exit.Code == 0 || state.Exit.Signal != syscall.SIGTERM.String() {
		t.Fatalf("canceled exit = %+v", state.Exit)
	}
	if _, err := os.Stat(filepath.Join(runDir, "pgid")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("command group was created after the signal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("command ran after the signal: %v", err)
	}
}

func TestLocal_signalBeforeGroupReturnsNilAndEndsTerminated(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	gate := startGatedProcess(t, local, ProcessSpec{ID: "starting", Argv: []string{"sh", "-c", "sleep 30 & wait"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}, "start")
	gate.await(t)
	runDir := filepath.Join(dir, "runs", "starting")
	if _, err := os.Stat(filepath.Join(runDir, "pgid")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pgid existed before the signal: %v", err)
	}
	if err := local.Signal(t.Context(), "starting", SignalTerm); err != nil {
		t.Fatal(err)
	}
	gate.release()
	state := waitForExit(t, local, "starting")
	if state.Exit.Code == 0 || state.Exit.Signal != syscall.SIGTERM.String() {
		t.Fatalf("signaled exit = %+v", state.Exit)
	}
	pgid, err := readProcessGroup(runDir)
	if err != nil {
		t.Fatalf("command never started: %v", err)
	}
	if !processGroupStopped(pgid) {
		t.Fatalf("process group %d outlived the signal", pgid)
	}
}

func newTestLocal(t *testing.T, dir string) *Local {
	t.Helper()
	local, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return local
}

func startTestProcess(t *testing.T, local *Local, spec ProcessSpec) {
	t.Helper()
	if err := local.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		err := local.Signal(context.Background(), spec.ID, SignalKill)
		if errors.Is(err, ErrProcessNotFound) {
			return
		}
		if err != nil {
			t.Errorf("cleanup process %s: %v", spec.ID, err)
			return
		}
		if err := waitShimExit(local, spec.ID); err != nil {
			t.Errorf("cleanup process %s: %v", spec.ID, err)
		}
	})
}

func TestLocal_sandboxConfinesWrites(t *testing.T) {
	if UnavailableCause() != "" {
		t.Skip("landlock ABI is 0")
	}
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	outside := filepath.Join(t.TempDir(), "outside")
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	script := `touch ./inside && touch "$1"; rc=$?; echo rc=$rc`
	startTestProcess(t, local, ProcessSpec{ID: "sandbox", Argv: []string{"sh", "-c", script, "_", outside}, Dir: dir, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{dir}}})
	state := waitForExit(t, local, "sandbox")
	if state.Exit.Code != 0 {
		t.Fatalf("sandboxed script failed: %+v output %s", state.Exit, state.Data)
	}
	if !strings.Contains(string(state.Data), "rc=1") {
		t.Fatalf("write outside the roots was not denied: %s", state.Data)
	}
	if _, err := os.Stat(filepath.Join(dir, "inside")); err != nil {
		t.Fatalf("write inside the roots failed: %v", err)
	}
	if _, err := os.Stat(outside); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file appeared outside the sandbox: %v", err)
	}
}

func TestLocal_sandboxDeniesWriteThroughSymlink(t *testing.T) {
	if UnavailableCause() != "" {
		t.Skip("landlock ABI is 0")
	}
	fixture := setupSymlinkEscape(t)
	local := newTestLocal(t, filepath.Join(fixture.dir, "runs"))
	script := `touch ./inside-ok; if echo pwned >> "$1"; then echo link-ok; else echo link-denied; fi`
	startTestProcess(t, local, ProcessSpec{ID: "symlink", Argv: []string{"sh", "-c", script, "_", fixture.link}, Dir: fixture.workspace, Env: fixture.env, Sandbox: Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{fixture.workspace}}})
	state := waitForExit(t, local, "symlink")
	if state.Exit.Code != 0 {
		t.Fatalf("sandboxed script failed: %+v output %s", state.Exit, state.Data)
	}
	if !strings.Contains(string(state.Data), "link-denied") {
		t.Fatalf("write through symlink was not denied: %s", state.Data)
	}
	if _, err := os.Stat(filepath.Join(fixture.workspace, "inside-ok")); err != nil {
		t.Fatalf("write inside the roots failed: %v", err)
	}
	data, err := os.ReadFile(fixture.outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "secret" {
		t.Fatalf("outside file changed through symlink: %q", data)
	}
}

type symlinkFixture struct {
	dir       string
	workspace string
	link      string
	outside   string
	env       []string
}

func setupSymlinkEscape(t *testing.T) symlinkFixture {
	t.Helper()
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	tmproot := filepath.Join(dir, "tmp")
	cache := filepath.Join(dir, "cache")
	home := filepath.Join(dir, "home")
	for _, path := range []string{workspace, tmproot, cache, home} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmproot)
	t.Setenv("XDG_CACHE_HOME", cache)
	env := setEnvironment(os.Environ(), "HOME", home)
	env = setEnvironment(env, "TMPDIR", tmproot)
	env = setEnvironment(env, "XDG_CACHE_HOME", cache)
	return symlinkFixture{dir: dir, workspace: workspace, link: link, outside: outside, env: env}
}

func waitShimExit(local *Local, id string) error {
	identity, err := readIdentity(filepath.Join(local.dir, id, "pid"))
	if err != nil {
		return err
	}
	return waitProcessExit(identity.pid, identity.start)
}

func waitForExit(t *testing.T, local *Local, id string) Output {
	t.Helper()
	if err := waitShimExit(local, id); err != nil {
		t.Fatalf("wait for shim %s: %v", id, err)
	}
	state, err := local.Read(t.Context(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if state.Exit == nil {
		t.Fatalf("shim %s exited without an exit record: %+v", id, state)
	}
	return state
}

func TestLocal_readDrainsTailAfterExit(t *testing.T) {
	local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
	runDir := filepath.Join(local.dir, "tail")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(runDir, "out")
	if err := os.WriteFile(outPath, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	local.afterSnapshot = func() {
		if err := os.WriteFile(outPath, []byte("abcdef"), 0o600); err != nil {
			t.Error(err)
			return
		}
		if err := writeExit(filepath.Join(runDir, "exit"), Exit{Code: 0, EndedAt: time.Now()}); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { local.afterSnapshot = nil })
	state, err := local.Read(t.Context(), "tail", 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(state.Data) != "abcdef" || state.Exit == nil || state.Exit.Code != 0 {
		t.Fatalf("terminal read = %q exit %+v, want abcdef with exit 0", state.Data, state.Exit)
	}
}

func TestProcessPageAllocationBound(t *testing.T) {
	dir := t.TempDir()
	want := bytes.Repeat([]byte("ab"), readPageSize/2)
	if err := os.WriteFile(filepath.Join(dir, "out"), append([]byte("prefix"), want...), 0o600); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		data, err := readAt(dir, 6, readPageSize)
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("read page: %d bytes, %v", len(data), err)
		}
	})
	if allocs > 12 {
		t.Fatalf("full output page allocated %.0f objects, want at most 12", allocs)
	}
}

func TestLocal_readDrainsMultiPageTerminal(t *testing.T) {
	local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
	runDir := filepath.Join(local.dir, "big")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("7"), 2*readPageSize+13)
	if err := os.WriteFile(filepath.Join(runDir, "out"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeExit(filepath.Join(runDir, "exit"), Exit{Code: 0, EndedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	state, err := local.Read(t.Context(), "big", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(state.Data, want) || state.Exit == nil {
		t.Fatalf("terminal read = %d bytes exit %+v, want %d with exit", len(state.Data), state.Exit, len(want))
	}
	if state.Next != int64(len(want)) {
		t.Fatalf("terminal cursor = %d, want %d", state.Next, len(want))
	}
}

func TestLocal_startRejectsUnsafeIDs(t *testing.T) {
	for _, id := range []string{"..", "/", ".", "a/b", "a\\b"} {
		dir := t.TempDir()
		runs := filepath.Join(dir, "runs")
		local := newTestLocal(t, runs)
		beforeParent := readDirNames(t, dir)
		beforeRuns := readDirNames(t, runs)
		spec := ProcessSpec{ID: id, Argv: []string{"sh", "-c", "exit 0"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}
		if err := local.Start(t.Context(), spec); err == nil {
			t.Errorf("Start(%q) = nil, want error", id)
		}
		if after := readDirNames(t, dir); !equalDirNames(beforeParent, after) {
			t.Errorf("Start(%q) changed parent of runs: %q vs %q", id, beforeParent, after)
		}
		if after := readDirNames(t, runs); !equalDirNames(beforeRuns, after) {
			t.Errorf("Start(%q) changed runs directory: %q vs %q", id, beforeRuns, after)
		}
	}
}

func TestLocal_startAcceptsNormalID(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	spec := ProcessSpec{ID: "same", Argv: []string{"sh", "-c", "exit 0"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}}
	startTestProcess(t, local, spec)
	entries := readDirNames(t, filepath.Join(dir, "runs"))
	if !equalDirNames(entries, []string{"same"}) {
		t.Fatalf("runs directory = %q, want [same]", entries)
	}
	state := waitForBoundedExit(t, local, "same", descendantExitBound)
	if state.Exit == nil || state.Exit.Code != 0 {
		t.Fatalf("exit = %+v, want code 0", state.Exit)
	}
}

func TestLocal_readPageRejectsUnsafeIDs(t *testing.T) {
	for _, id := range []string{"..", "/", "a/b"} {
		dir := t.TempDir()
		local := newTestLocal(t, filepath.Join(dir, "runs"))
		if _, err := local.ReadPage(t.Context(), id, 0, 100); err == nil {
			t.Errorf("ReadPage(%q) = nil, want error", id)
		}
	}
}

func TestLocal_readPageReadsNormalID(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	startTestProcess(t, local, ProcessSpec{ID: "same", Argv: []string{"sh", "-c", "echo hi"}, Dir: dir, Sandbox: Sandbox{Mode: SandboxOff}})
	state, err := local.ReadPage(t.Context(), "same", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if state.Path != filepath.Join(dir, "runs", "same", "out") {
		t.Fatalf("ReadPage path = %q, want runs/same/out", state.Path)
	}
}

func TestLocal_signalRejectsUnsafeIDs(t *testing.T) {
	for _, id := range []string{"..", "/", "a/b"} {
		dir := t.TempDir()
		local := newTestLocal(t, filepath.Join(dir, "runs"))
		if err := local.Signal(t.Context(), id, SignalTerm); err == nil {
			t.Errorf("Signal(%q) = nil, want error", id)
		}
	}
}

func readDirNames(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func equalDirNames(a, b []string) bool {
	return slices.Equal(a, b)
}
