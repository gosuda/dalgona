//go:build gui && !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	pathStartMarker       = "__DALGONA_PATH_START__"
	pathEndMarker         = "__DALGONA_PATH_END__"
	shellProbeTimeout     = 2 * time.Second
	shellProbeWaitDelay   = 250 * time.Millisecond
	shellProbeOutputLimit = 64 << 10
)

type shellProbeBuffer struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (b *shellProbeBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - b.buf.Len(); n > room {
		b.over = true
		p = p[:max(0, room)]
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func resolveLoginPath(ctx context.Context, current string) string {
	shell := loginShellPath(os.Getenv("SHELL"))
	probed := probeShellPath(ctx, shell)
	fallback := strings.Join(fallbackPathDirs(userHome(), runtime.GOOS), string(os.PathListSeparator))
	return mergePathList(string(os.PathListSeparator), false, probed, current, fallback)
}

func loginShellPath(envShell string) string {
	if envShell != "" && filepath.IsAbs(envShell) {
		if info, err := os.Stat(envShell); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return envShell
		}
	}
	return "/bin/sh"
}

func shellProbeArgs(shell string) ([]string, bool) {
	switch filepath.Base(shell) {
	case "sh", "bash", "zsh", "dash", "ksh", "mksh", "ash":
		return []string{"-l", "-c", "printf '\\n" + pathStartMarker + "%s" + pathEndMarker + "\\n' \"$PATH\""}, true
	case "fish":
		return []string{"-l", "-c", "printf '\\n" + pathStartMarker + "%s" + pathEndMarker + "\\n' (string join : $PATH)"}, true
	default:
		return nil, false
	}
}

func probeShellPath(ctx context.Context, shell string) string {
	args, ok := shellProbeArgs(shell)
	if !ok {
		shell = "/bin/sh"
		args, _ = shellProbeArgs(shell)
	}
	probeCtx, cancel := context.WithTimeout(ctx, shellProbeTimeout)
	defer cancel()
	out := &shellProbeBuffer{limit: shellProbeOutputLimit}
	cmd := exec.CommandContext(probeCtx, shell, args...) //nolint:gosec // shell is validated by loginShellPath and shellProbeArgs with hard timeout
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = shellProbeWaitDelay
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	cmd.Cancel = func() error {
		return killShellProbeGroup(cmd.Process)
	}
	err := cmd.Run()
	_ = killShellProbeGroup(cmd.Process)
	if out.over || probeCtx.Err() != nil {
		return ""
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return ""
	}
	return extractMarkedPath(out.buf.String())
}

func killShellProbeGroup(p *os.Process) error {
	if p == nil || p.Pid <= 0 {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func extractMarkedPath(out string) string {
	start := strings.LastIndex(out, pathStartMarker)
	if start < 0 {
		return ""
	}
	rest := out[start+len(pathStartMarker):]
	end := strings.Index(rest, pathEndMarker)
	if end < 0 {
		return ""
	}
	return strings.Trim(rest[:end], "\r\n")
}

func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}
