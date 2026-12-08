//go:build gui && !windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	pathStartMarker   = "__DALGONA_PATH_START__"
	pathEndMarker     = "__DALGONA_PATH_END__"
	shellProbeTimeout = 2 * time.Second
)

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
	out, err := exec.CommandContext(probeCtx, shell, args...).Output() //nolint:gosec // shell is validated by loginShellPath and shellProbeArgs with hard timeout
	if err != nil {
		return ""
	}
	return extractMarkedPath(string(out))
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
