package rpcserver

import (
	"fmt"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func openSnapshot(t *testing.T, table *historyTable, id, replace string, now time.Time) *historySnapshot {
	t.Helper()
	snap := &historySnapshot{id: id, threadID: "thread", expires: now.Add(5 * time.Minute)}
	if err := table.publish(snap, replace, now); err != nil {
		t.Fatalf("publish %s: %v", id, err)
	}
	return snap
}

func requireHeld(t *testing.T, table *historyTable, base int64, want int, what string) {
	t.Helper()
	if table.held != want || daemonHistories.Load() != base+int64(want) {
		t.Fatalf("%s: connection holds %d and the daemon %d, want %d over the base %d", what, table.held, daemonHistories.Load(), want, base)
	}
}

func TestHistoryHandleExpiresFiveMinutesAfterItsLastRead(t *testing.T) {
	base := daemonHistories.Load()
	table := newHistoryTable()
	t.Cleanup(table.closeAll)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	openSnapshot(t, table, "idle", "", start)
	openSnapshot(t, table, "read", "", start)
	for _, at := range []time.Duration{4 * time.Minute, 8*time.Minute + 59*time.Second} {
		snap, err := table.acquire("read", start.Add(at))
		if err != nil {
			t.Fatalf("read at %v: %v", at, err)
		}
		table.done(snap)
	}
	requireHeld(t, table, base, 2, "before any expiry")
	_, err := table.acquire("idle", start.Add(5*time.Minute+time.Nanosecond))
	refusedWith(t, err, rpc.ErrorExpired)
	requireHeld(t, table, base, 1, "after the idle handle expired")
	_, err = table.acquire("read", start.Add(14*time.Minute))
	refusedWith(t, err, rpc.ErrorExpired)
	requireHeld(t, table, base, 0, "after both handles expired")
}

func TestHistoryDaemonRefusesTheSixtyFifthSnapshot(t *testing.T) {
	base := daemonHistories.Load()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tables := make([]*historyTable, 9)
	for i := range tables {
		tables[i] = newHistoryTable()
		t.Cleanup(tables[i].closeAll)
	}
	free := 64 - int(base)
	for i := range free {
		openSnapshot(t, tables[i/8], fmt.Sprint("h", i), "", now)
	}
	extra := &historySnapshot{id: "extra", threadID: "thread", expires: now.Add(5 * time.Minute)}
	refusedWith(t, tables[8].publish(extra, "", now), rpc.ErrorLimitExceeded)
	if tables[8].held != 0 || daemonHistories.Load() != 64 {
		t.Fatalf("after the refusal the connection holds %d and the daemon %d, want 0 and 64", tables[8].held, daemonHistories.Load())
	}
	kept, err := tables[0].acquire("h0", now)
	if err != nil {
		t.Fatalf("the refusal evicted a snapshot of another connection: %v", err)
	}
	tables[0].done(kept)
	tables[0].close("h0")
	if err := tables[8].publish(extra, "", now); err != nil {
		t.Fatalf("a snapshot after one daemon slot became free: %v", err)
	}
	for _, table := range tables {
		table.closeAll()
	}
	if held := daemonHistories.Load(); held != base {
		t.Fatalf("the daemon holds %d snapshots after every connection closed, want %d", held, base)
	}
}

func TestHistoryLeasedSnapshotNeedsAFreeSlotForItsReplacement(t *testing.T) {
	base := daemonHistories.Load()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	table := newHistoryTable()
	t.Cleanup(table.closeAll)
	for i := range 8 {
		openSnapshot(t, table, fmt.Sprint("h", i), "", now)
	}
	leased, err := table.acquire("h0", now)
	if err != nil {
		t.Fatal(err)
	}
	next := &historySnapshot{id: "next", threadID: "thread", expires: now.Add(5 * time.Minute)}
	refusedWith(t, table.publish(next, "h0", now), rpc.ErrorLimitExceeded)
	for i := range 8 {
		snap, readErr := table.acquire(fmt.Sprint("h", i), now)
		if readErr != nil {
			t.Fatalf("the refused replacement invalidated h%d: %v", i, readErr)
		}
		table.done(snap)
	}
	table.close("h7")
	requireHeld(t, table, base, 7, "after one slot became free")
	if pubErr := table.publish(next, "h0", now); pubErr != nil {
		t.Fatalf("replacing a leased snapshot with one free slot: %v", pubErr)
	}
	requireHeld(t, table, base, 8, "while the admitted read keeps the old snapshot")
	_, err = table.acquire("h0", now)
	refusedWith(t, err, rpc.ErrorExpired)
	table.done(leased)
	requireHeld(t, table, base, 7, "after the admitted read finished")
}

func TestHistoryCloseStopsNewReadsAndKeepsAdmittedOnes(t *testing.T) {
	base := daemonHistories.Load()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	table := newHistoryTable()
	t.Cleanup(table.closeAll)
	openSnapshot(t, table, "idle", "", now)
	openSnapshot(t, table, "busy", "", now)
	admitted, err := table.acquire("busy", now)
	if err != nil {
		t.Fatal(err)
	}
	table.close("idle")
	table.close("busy")
	for _, id := range []string{"idle", "busy"} {
		_, err = table.acquire(id, now)
		refusedWith(t, err, rpc.ErrorExpired)
	}
	requireHeld(t, table, base, 1, "while one admitted read is open")
	table.done(admitted)
	requireHeld(t, table, base, 0, "after the admitted read finished")
}

func TestHistoryCloseExpiresTheHandleOnTheWire(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connectNative(ServeOptions{})
	threadID := c.startThread(r)
	var snap rpc.HistorySnapshot
	c.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &snap)
	c.ok("dalgona/history/page", map[string]string{"historyId": snap.HistoryID}, nil)
	for range 2 {
		var closed struct {
			Closed bool `json:"closed"`
		}
		c.ok("dalgona/history/close", map[string]string{"historyId": snap.HistoryID}, &closed)
		if !closed.Closed {
			t.Fatal("dalgona/history/close did not report closed:true")
		}
	}
	_ = c.failsWith("dalgona/history/page", map[string]string{"historyId": snap.HistoryID}, rpc.ErrorExpired)
}
