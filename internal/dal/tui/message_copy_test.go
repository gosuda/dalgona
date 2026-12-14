package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestWelcomeKeepsProjectOnOneRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{Cwd: filepath.FromSlash(strings.Repeat("/長い", 40) + "/project")})
	m.conn.product, m.conn.version = "dal", "v1"
	m.screen.width = 60
	row := stripANSI(strings.Join(m.welcomeLines(""), "\n"))
	if m.screen.cells(row) >= 60 || !strings.HasPrefix(row, "dal v1 · ...") || !strings.HasSuffix(row, filepath.FromSlash("/project")) || strings.Contains(row, "\n") {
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

func TestOperationFailureExplainsRecoveryWithoutWireText(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.applyResult(resultMsg{op: "resumed", err: errors.New("rpc error -32602: unknown thread missing")})
	if m.notice != "Resume failed: unknown thread missing. Run /resume to pick a thread, or /new." {
		t.Errorf("resume notice: %q", m.notice)
	}
	m.applyResult(resultMsg{op: "forkTree", err: &rpc.RPCError{Message: "offline."}})
	if m.notice != "Turn list failed: offline. Retry, use /resume, or start a thread with /new." {
		t.Errorf("fork notice: %q", m.notice)
	}
	m.setStatusHide([]any{"model"})
	if m.notice != "The model segment cannot be hidden." {
		t.Errorf("status notice: %q", m.notice)
	}
}

func TestHelpExplainsPriorityReviewModelsAndMotion(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	body := strings.Join(strings.Fields(strings.Join(plainBody(m.helpBody()), " ")), " ")
	for _, want := range []string{"/clear and /exit are never queued", "Clear model context and keep thread history", "Exit the terminal interface", "@m: lists active preset roles first, then models in catalog order", "highlighted command or @ mention", "full output and diffs", "Decider", "DAL_NO_MOTION=1 stops the live dot"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing help: %s", want)
		}
	}
}
