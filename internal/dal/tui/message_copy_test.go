package tui

import (
	"strings"
	"testing"
)

func TestWelcomeKeepsProjectOnOneRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{Cwd: strings.Repeat("/長い", 40) + "/project"})
	m.conn.product, m.conn.version = "dal", "v1"
	m.screen.width = 60
	row := stripANSI(strings.Join(m.welcomeLines(""), "\n"))
	if m.screen.cells(row) >= 60 || !strings.HasPrefix(row, "dal v1 · ...") || !strings.HasSuffix(row, "/project") || strings.Contains(row, "\n") {
		t.Fatalf("wrapped or lost project: %q", row)
	}
	m.conn.opts.Cwd = "/work/line\nbreak"
	if got := stripANSI(strings.Join(m.welcomeLines(""), "\n")); strings.Contains(got, "\n") {
		t.Fatalf("directory broke welcome row: %q", got)
	}
	m.conn.opts.Cwd = ""
	if got := stripANSI(strings.Join(m.welcomeLines(""), "\n")); got != "dal v1" {
		t.Fatalf("dangling delimiter: %q", got)
	}
}
