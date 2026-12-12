//go:build unix

package exec

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	osExec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestHelperSpawnLeasedBackgroundAndExit(t *testing.T) {
	runsDir := os.Getenv("DALGONA_TEST_LEASE_RUNS_DIR")
	if runsDir == "" {
		return
	}
	pidFile := os.Getenv("DALGONA_TEST_LEASE_PID_FILE")
	cwd := os.Getenv("DALGONA_TEST_LEASE_CWD")
	local, err := runner.NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	et := New()
	cmd := fmt.Sprintf("echo $$ > %q; exec sleep 30", pidFile)
	args := fmt.Sprintf(`{"command":%q,"background":true,"job_id":"orphan-lease","lease_ms":5000}`, cmd)
	env := tool.Env{Runner: local, Cwd: cwd, Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	if _, err := et.Run(t.Context(), tool.Call{ID: "call-orphan", Args: jsontext.Value(args)}, env); err != nil {
		t.Fatal(err)
	}
	waitFileNonEmpty(t, pidFile, 5*time.Second)
	if _, err := et.Run(t.Context(), tool.Call{ID: "call-shorten", Args: jsontext.Value(`{"action":"poll","job_id":"orphan-lease","lease_ms":800}`)}, env); err != nil {
		t.Fatal(err)
	}
	syscall.Exit(0)
}

func TestExecBackgroundLeaseEnforcedAfterHostExit(t *testing.T) {
	runsDir := t.TempDir()
	cwd := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := osExec.CommandContext(t.Context(), exe, "-test.run=^TestHelperSpawnLeasedBackgroundAndExit$")
	helper.Env = append(os.Environ(),
		"DALGONA_TEST_LEASE_RUNS_DIR="+runsDir,
		"DALGONA_TEST_LEASE_PID_FILE="+pidFile,
		"DALGONA_TEST_LEASE_CWD="+cwd,
	)
	if runErr := helper.Run(); runErr != nil {
		t.Fatalf("helper failed: %v", runErr)
	}

	pid := readPIDFromFile(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if !pidAlive(pid) {
		t.Fatalf("background process pid=%d exited before lease elapsed", pid)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) && exitFileExists(runsDir, "orphan-lease") {
			if _, err := os.Stat(filepath.Join(runsDir, "orphan-lease", "cancel")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancel file exists after lease expiry (err=%v); want detached shim lease enforcement without host cancel", err)
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("background process pid=%d survived past 800ms lease after owner exit (alive=%v exitFile=%v)", pid, pidAlive(pid), exitFileExists(runsDir, "orphan-lease"))
}

func TestExecBackgroundLeaseRenewalKeepsShimAliveThenExpires(t *testing.T) {
	runsDir := t.TempDir()
	local, err := runner.NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	et := New()
	t.Cleanup(func() { _ = et.Close() })
	env := tool.Env{Runner: local, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	_ = mustExecCall(t, et, env, "renew-start", `{"command":"echo alive; sleep 30","background":true,"job_id":"renew-job","lease_ms":1200}`)
	for range 6 {
		time.Sleep(250 * time.Millisecond)
		polled := mustExecCall(t, et, env, "renew-poll", `{"action":"poll","job_id":"renew-job","lease_ms":1200}`)
		if !strings.Contains(string(polled.Output), "status=running") {
			t.Fatalf("poll during renewal = %q, want status=running", polled.Output)
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if exitFileExists(runsDir, "renew-job") {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("renewed background job did not expire after polling stopped")
}

func waitFileNonEmpty(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func readPIDFromFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid pid %q", string(data))
	}
	return pid
}

func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func exitFileExists(runsDir, id string) bool {
	_, err := os.Stat(filepath.Join(runsDir, id, "exit"))
	return err == nil
}
