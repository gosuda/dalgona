package tui

import (
	"path/filepath"
	"testing"
)

func TestWelcomeDoesNotSplitDirectoryComponents(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.conn.product = "dal"
	m.conn.version = "v1"
	m.conn.opts.Cwd = filepath.FromSlash("/projects/長い名前/e\u0301/界")
	want := filepath.FromSlash("dal v1 · .../e\u0301/界")
	m.screen.width = m.screen.cells(want) + 4
	if got := stripANSI(m.welcomeLines("")[0]); got != want {
		t.Fatalf("partial directory component: %q, want %q", got, want)
	}
}
