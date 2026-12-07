//go:build !windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonTightensALooseHomeBeforeItReadsConfig(t *testing.T) {
	home := shortDaemonHome(t)
	t.Setenv("DALGONA_HOME", home)
	if err := os.Chmod(home, 0o755); err != nil { //nolint:gosec // deliberate loose permissions to test tightening
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = = broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut strings.Builder
	code := runDaemon(t.Context(), nil, stdio{in: strings.NewReader(""), out: io.Discard, errOut: &errOut})
	if code != 1 || !strings.Contains(errOut.String(), "config.toml") {
		t.Fatalf("daemon exit %d with %q, want exit 1 on the config.toml parse error", code, errOut.String())
	}
	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("home mode = %04o when config.toml was read, want 0700", got)
	}
}
