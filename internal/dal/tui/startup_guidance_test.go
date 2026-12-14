package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestWelcomeReservesLastCell(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 40
	long := strings.Repeat("界", 20)
	for _, fields := range [][3]string{
		{long, "v1", "model"},
		{"dal", long, "model"},
		{"dal", "v1", long},
	} {
		m.conn.product, m.conn.version = fields[0], fields[1]
		row := stripANSI(m.welcomeLines(fields[2])[0])
		if got := m.screen.cells(row); got > 39 {
			t.Errorf("welcome used %d of 40 cells: %q", got, row)
		}
	}
}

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

func TestNewThreadMissingModelOffersModelAndPreset(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.applyResult(resultMsg{op: "new", err: &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}})
	if !strings.Contains(m.notice, "/model") || !strings.Contains(m.notice, "/preset") || strings.Contains(m.notice, "agent:") {
		t.Fatalf("missing model recovery: %q", m.notice)
	}
}
