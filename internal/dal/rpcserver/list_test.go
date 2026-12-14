package rpcserver

import (
	"math"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestThreadListRejectsNegativeLimit(t *testing.T) {
	r := newDalgonaRig(t)
	c := r.connect()
	var page rpc.ThreadListResponse
	c.ok("thread/list", map[string]any{"limit": 1}, &page)
	c.fails("thread/list", map[string]any{"limit": -5}, -32602, "invalid limit -5")
	c.fails("thread/list", map[string]any{"cursor": "0", "limit": -1}, -32602, "invalid limit -1")
}

func TestThreadListClampsHugeLimit(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	startThread(t, r, c, nil)
	var list rpc.ThreadListResponse
	c.ok("thread/list", map[string]any{"cursor": "1", "limit": math.MaxInt64}, &list)
	if len(list.Data) != 0 {
		t.Fatalf("rows=%d, want 0", len(list.Data))
	}
}

func TestThreadListZeroLimitReturnsNoRows(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	startThread(t, r, c, nil)
	var list rpc.ThreadListResponse
	c.ok("thread/list", map[string]any{"limit": 0}, &list)
	if len(list.Data) != 0 {
		t.Fatalf("rows=%d, want 0", len(list.Data))
	}
	if list.NextCursor != "0" {
		t.Fatalf("cursor=%q, want 0", list.NextCursor)
	}
}

func TestThreadListNullLimitUsesDefault(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	first := startThread(t, r, c, nil)
	second := startThread(t, r, c, nil)
	var list rpc.ThreadListResponse
	c.ok("thread/list", map[string]any{"limit": nil}, &list)
	if len(list.Data) != 2 || list.NextCursor != "" {
		t.Fatalf("rows=%d cursor=%q, want 2 rows and empty cursor", len(list.Data), list.NextCursor)
	}
	seen := map[string]bool{list.Data[0].ID: true, list.Data[1].ID: true}
	if !seen[first] || !seen[second] {
		t.Fatalf("ids=%v, want %q and %q", seen, first, second)
	}
}
