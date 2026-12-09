//go:build gui && !windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExtractMarkedPathHandlesNoisyLoginBanner(t *testing.T) {
	banner := "Welcome to zsh!\n\x1b[32mmotd\x1b[0m\n" + pathStartMarker + "/opt/custom/bin:/usr/bin" + pathEndMarker + "\ntrailer\n"
	if got := extractMarkedPath(banner); got != "/opt/custom/bin:/usr/bin" {
		t.Fatalf("extractMarkedPath = %q, want %q", got, "/opt/custom/bin:/usr/bin")
	}
	if got := extractMarkedPath("no markers here"); got != "" {
		t.Fatalf("extractMarkedPath without markers = %q, want empty", got)
	}
}

func TestResolveLoginPathProbesScriptAndFallsBackSafely(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "fake-shell-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "bash")
	body := "#!/bin/sh\necho 'noisy banner'\nprintf '\\n" + pathStartMarker + "%s" + pathEndMarker + "\\n' '" + binDir + ":/usr/bin'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", script)
	t.Setenv("PATH", "/custom/launcher/bin:/usr/bin")
	applyLoginShellPath(t.Context())
	got := os.Getenv("PATH")
	if !strings.HasPrefix(got, binDir+":") || !strings.Contains(got, "/custom/launcher/bin") {
		t.Fatalf("resolved PATH = %q, want %q prefix and preserved launcher dir", got, binDir)
	}

	t.Setenv("SHELL", filepath.Join(dir, "missing-shell"))
	fallback := resolveLoginPath(t.Context(), "/launcher/bin")
	if !strings.Contains(fallback, "/launcher/bin") || !strings.Contains(fallback, "/usr/bin") {
		t.Fatalf("fallback PATH = %q, expected launcher and standard dirs", fallback)
	}
}

func TestProbeShellPathRespectsContextCancellation(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "bash")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got := probeShellPath(ctx, script); got != "" {
		t.Fatalf("canceled probeShellPath = %q, want empty", got)
	}
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid pid file content %q: %v", string(raw), err)
	}
	return pid
}

func processGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	rest := string(raw)
	closeIdx := strings.LastIndexByte(rest, ')')
	if closeIdx < 0 || closeIdx+2 >= len(rest) {
		return false
	}
	return rest[closeIdx+2] == 'Z' || rest[closeIdx+2] == 'X'
}

func awaitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if processGone(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("background child pid %d survived probeShellPath", pid)
}

func TestProbeShellPathReapsBackgroundChildHoldingStdout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "bash")
	body := "#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nprintf '\\n" + pathStartMarker + "/opt/bg-ok:/usr/bin" + pathEndMarker + "\\n'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	done := make(chan string, 1)
	go func() {
		done <- probeShellPath(t.Context(), script)
	}()
	select {
	case got := <-done:
		if got != "/opt/bg-ok:/usr/bin" {
			t.Fatalf("probeShellPath with background child = %q, want %q", got, "/opt/bg-ok:/usr/bin")
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("probeShellPath hung waiting on background child holding stdout")
	}
	awaitProcessGone(t, readPIDFile(t, pidFile))
}

func TestProbeShellPathCapsOversizedOutput(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "bash")
	body := "#!/bin/sh\ndd if=/dev/zero bs=1024 count=256 2>/dev/null | tr '\\0' 'a'\nprintf '\\n" + pathStartMarker + "/opt/huge:/usr/bin" + pathEndMarker + "\\n'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := probeShellPath(t.Context(), script); got != "" {
		t.Fatalf("oversized probeShellPath = %q, want empty when output exceeds cap", got)
	}

	buf := &shellProbeBuffer{limit: shellProbeOutputLimit}
	chunk := make([]byte, 32<<10)
	for range 8 {
		n, err := buf.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("shellProbeBuffer.Write = (%d, %v), want (%d, nil)", n, err, len(chunk))
		}
	}
	if !buf.over || buf.buf.Len() != shellProbeOutputLimit {
		t.Fatalf("shellProbeBuffer = (over=%v, len=%d), want (true, %d)", buf.over, buf.buf.Len(), shellProbeOutputLimit)
	}
}

func TestProbeShellPathCancelKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "bash")
	body := "#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if got := probeShellPath(ctx, script); got != "" {
		t.Fatalf("canceled probeShellPath = %q, want empty", got)
	}
	awaitProcessGone(t, readPIDFile(t, pidFile))
}
