//go:build unix

package rpcserver

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTerminalOpenRefusesSizesOutsideTheGridBounds(t *testing.T) {
	tr := newTerminalRig(t, "read line\n")
	for _, size := range [][2]int{{19, 24}, {241, 24}, {80, 4}, {80, 121}} {
		params := map[string]any{"workspaceId": tr.workspaceID, "columns": size[0], "rows": size[1], "operationId": rpc.NewOperationID()}
		_ = tr.c.failsWith("dalgona/terminal/open", params, rpc.ErrorInvalidParams)
	}
	if opened := len(tr.host.all()); opened != 0 {
		t.Fatalf("refused opens left %d terminals", opened)
	}
	for _, size := range [][2]int{{20, 5}, {240, 120}} {
		if opened := tr.open(size[0], size[1]); opened.Checkpoint.Columns != size[0] || opened.Checkpoint.Rows != size[1] {
			t.Fatalf("open %dx%d checkpoint is %dx%d", size[0], size[1], opened.Checkpoint.Columns, opened.Checkpoint.Rows)
		}
	}
}

func TestTerminalReadAndCheckpointLimitsAreBounded(t *testing.T) {
	tr := newTerminalRig(t, "read line\n")
	opened := tr.open(80, 24)
	id, att := opened.Identity.TerminalID, opened.Attachment.AttachmentID
	read := func(limit, wait int) map[string]any {
		return map[string]any{"terminalId": id, "attachmentId": att, "offset": "0", "afterResizeOrdinal": "0", "limit": limit, "waitMs": wait}
	}
	for _, params := range []map[string]any{read(0, 0), read(64<<10+1, 0), read(1, -1), read(1, 1001)} {
		_ = tr.c.failsWith("dalgona/terminal/read", params, rpc.ErrorInvalidParams)
	}
	for _, params := range []map[string]any{read(1, 0), read(64<<10, 0)} {
		tr.c.ok("dalgona/terminal/read", params, nil)
	}
	checkpoint := func(limit int) map[string]any {
		return map[string]any{"terminalId": id, "attachmentId": att, "checkpointId": opened.Checkpoint.CheckpointID, "limit": limit}
	}
	for _, limit := range []int{0, 256<<10 + 1} {
		_ = tr.c.failsWith("dalgona/terminal/checkpoint/read", checkpoint(limit), rpc.ErrorInvalidParams)
	}
	for _, limit := range []int{1, 256 << 10} {
		tr.c.ok("dalgona/terminal/checkpoint/read", checkpoint(limit), nil)
	}
}

func TestTerminalResizeAndWriteBoundsFailBeforeTheirEffects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		w := h.writer()
		for _, size := range [][2]int{{19, 30}, {241, 30}, {100, 4}, {100, 121}} {
			_, err := w.resize(1, size[0], size[1])
			refusedWith(t, err, rpc.ErrorInvalidParams)
		}
		h.term.mu.Lock()
		recorded := h.term.resizes.latest()
		h.term.mu.Unlock()
		if sized := h.proc.resizes(); len(sized) != 0 || recorded != 0 {
			t.Fatalf("refused resizes reached the PTY %v and recorded ordinal %d", sized, recorded)
		}
		w.resizes(1, 20, terminalResizedWire{AcceptedSeq: "1", Ordinal: "1", Offset: "0", Columns: 20, Rows: 30})
		_, err := w.write(1, strings.Repeat("x", 16<<10+1))
		refusedWith(t, err, rpc.ErrorLimitExceeded)
		if written := h.proc.writes(); len(written) != 0 {
			t.Fatalf("a refused write reached the PTY: %d writes", len(written))
		}
		w.accepts(1, strings.Repeat("y", 16<<10))
		if written := h.proc.writes(); len(written) != 1 || len(written[0]) != 16<<10 {
			t.Fatalf("the PTY received %d writes, want one of 16 KiB", len(written))
		}
		h.finish()
	})
}
