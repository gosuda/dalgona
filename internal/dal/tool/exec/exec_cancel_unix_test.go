//go:build !windows

package exec

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestExecCancelWithPipeHoldingGrandchildReturnsPromptlyAndReaps(t *testing.T) {
	env, closeRunner := testEnv(t)
	defer closeRunner()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := pipeHoldGrandchildScript(pidFile, ready)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan execOutcome, 1)
	go func() {
		args := jsontext.Value(`{"command":` + strconv.Quote(script) + `,"escalate":true}`)
		result, err := New().Run(ctx, tool.Call{ID: "pipe-cancel", Args: args}, env)
		done <- execOutcome{result: result, runErr: err}
	}()
	waitForPath(t, ready, cancel)
	started := time.Now()
	cancel()
	outcome := awaitExecOutcome(t, done)
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("cancel with pipe-holding grandchild took %s, want bounded escalation under 4s", elapsed)
	}
	if !errors.Is(outcome.runErr, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", outcome.runErr)
	}
	if outcome.result.OK {
		t.Fatal("canceled run reported OK")
	}
	requireGrandchildReaped(t, pidFile)
}

func TestExecTimeoutWithPipeHoldingGrandchildReapsAndSettles(t *testing.T) {
	env, closeRunner := testEnv(t)
	defer closeRunner()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := pipeHoldGrandchildScript(pidFile, ready)
	toolExec := New()
	toolExec.grace = 200 * time.Millisecond
	toolExec.killWait = 5 * time.Second
	args := jsontext.Value(`{"command":` + strconv.Quote(script) + `,"timeout_ms":500,"escalate":true}`)
	result, err := toolExec.Run(t.Context(), tool.Call{ID: "pipe-timeout", Args: args}, env)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want timeout", err)
	}
	if result.OK || result.ExitCode == nil {
		t.Fatalf("result = %+v, want nonzero settled exit", result)
	}
	requireGrandchildReaped(t, pidFile)
}

func pipeHoldGrandchildScript(pidFile, ready string) string {
	inner := `trap "" TERM; echo $$ > ` + strconv.Quote(pidFile) + `; : > ` + strconv.Quote(ready) + `; exec sleep 300`
	if runtime.GOOS == "linux" {
		return `setsid sh -c ` + strconv.Quote(inner) + ` & sleep 300`
	}
	return `sh -c ` + strconv.Quote(inner) + ` & sleep 300`
}

func requireGrandchildReaped(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("parse grandchild pid %q: %v", data, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if grandchildGone(pid) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("grandchild %d survived cancellation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func grandchildGone(pid int) bool {
	if runtime.GOOS == "linux" {
		_, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/stat")
		return errors.Is(err, fs.ErrNotExist)
	}
	return syscall.Kill(pid, 0) != nil
}
