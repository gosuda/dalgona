//go:build gui && !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
