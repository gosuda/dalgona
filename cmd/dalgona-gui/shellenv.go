//go:build gui

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func applyLoginShellPath(ctx context.Context) {
	current := os.Getenv("PATH")
	next := resolveLoginPath(ctx, current)
	if next != "" && next != current {
		_ = os.Setenv("PATH", next)
	}
}

func mergePathList(sep string, caseFold bool, raw ...string) string {
	seen := map[string]struct{}{}
	var merged []string
	for _, list := range raw {
		for entry := range strings.SplitSeq(list, sep) {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			key := trimmed
			if caseFold {
				key = strings.ToLower(trimmed)
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			merged = append(merged, trimmed)
		}
	}
	return strings.Join(merged, sep)
}

func fallbackPathDirs(home, goos string) []string {
	var dirs []string
	if goos == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/opt/homebrew/sbin")
	}
	if goos != "windows" {
		dirs = append(dirs, "/usr/local/bin")
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		dirs = append(dirs, "/usr/bin", "/bin")
		if goos == "darwin" {
			dirs = append(dirs, "/usr/sbin", "/sbin")
		}
	}
	return dirs
}
