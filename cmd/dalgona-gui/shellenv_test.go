//go:build gui

package main

import (
	"slices"
	"testing"
)

func TestMergePathList(t *testing.T) {
	got := mergePathList(":", false, "/opt/homebrew/bin:/usr/bin", " /usr/bin : /Users/a/.local/bin : ", "/bin:/opt/homebrew/bin")
	want := "/opt/homebrew/bin:/usr/bin:/Users/a/.local/bin:/bin"
	if got != want {
		t.Fatalf("mergePathList unix = %q, want %q", got, want)
	}

	gotWin := mergePathList(";", true, `C:\Windows\System32;c:\tools`, `C:\Tools;D:\Bin`)
	wantWin := `C:\Windows\System32;c:\tools;D:\Bin`
	if gotWin != wantWin {
		t.Fatalf("mergePathList windows = %q, want %q", gotWin, wantWin)
	}
}

func TestFallbackPathDirs(t *testing.T) {
	darwin := fallbackPathDirs("/Users/ada", "darwin")
	if !slices.Contains(darwin, "/opt/homebrew/bin") || !slices.Contains(darwin, "/Users/ada/.local/bin") {
		t.Fatalf("darwin fallback missing expected entries: %v", darwin)
	}
	linux := fallbackPathDirs("/home/ada", "linux")
	if slices.Contains(linux, "/opt/homebrew/bin") || !slices.Contains(linux, "/home/ada/.local/bin") {
		t.Fatalf("linux fallback unexpected entries: %v", linux)
	}
	if win := fallbackPathDirs(`C:\Users\ada`, "windows"); len(win) != 0 {
		t.Fatalf("windows fallback expected empty, got %v", win)
	}
}
