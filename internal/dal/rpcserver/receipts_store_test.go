package rpcserver

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func operationIDAt(at time.Time, n int) string {
	millis := uint64(at.UnixMilli())
	return fmt.Sprintf("%08x-%04x-7000-8000-%012x", millis>>16, millis&0xffff, n)
}

func requireOperationKind(t *testing.T, err error, kind rpc.ErrorKind, id, what string) {
	t.Helper()
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != kind || data.OperationID != id {
		t.Fatalf("%s: error %v, want %s naming %s", what, err, kind, id)
	}
}

func emptyReceiptStore(t *testing.T) *receiptStore {
	t.Helper()
	dir := t.TempDir()
	return &receiptStore{dir: dir, receipts: map[string]*receipt{}}
}

func TestReceiptInProgressDuplicateIsBusy(t *testing.T) {
	store := emptyReceiptStore(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	op := operation{method: "turn/start", id: operationIDAt(now, 1), digest: "d"}
	rec, replay, err := store.reserve(op, now)
	if err != nil || replay {
		t.Fatalf("first reservation: replay %v, error %v", replay, err)
	}
	_, replay, err = store.reserve(op, now.Add(time.Second))
	if !replay {
		t.Fatal("a duplicate of a reserved operation was admitted as new")
	}
	requireOperationKind(t, err, rpc.ErrorBusy, op.id, "a duplicate while reserved")
	store.mark(rec, stateRunning)
	_, _, err = store.reserve(op, now.Add(2*time.Second))
	requireOperationKind(t, err, rpc.ErrorBusy, op.id, "a duplicate while running")
	if finishErr := store.finish(rec, emptyObject(), nil, false); finishErr != nil {
		t.Fatal(finishErr)
	}
	if _, replay, err = store.reserve(op, now.Add(3*time.Second)); err != nil || !replay {
		t.Fatalf("a duplicate after success: replay %v, error %v, want the recorded outcome", replay, err)
	}
}

func TestReceiptAdmitsIdentifiersInsideTheClockWindow(t *testing.T) {
	store := emptyReceiptStore(t)
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		at   time.Time
		kind rpc.ErrorKind
	}{
		{now.Add(6 * time.Minute), rpc.ErrorInvalidParams},
		{now.Add(5*time.Minute + time.Second), rpc.ErrorInvalidParams},
		{now.Add(4 * time.Minute), ""},
		{now.Add(-23 * time.Hour), ""},
		{now.Add(-24*time.Hour - time.Second), rpc.ErrorInvalidParams},
	}
	for i, tc := range cases {
		id := operationIDAt(tc.at, i)
		_, _, err := store.reserve(operation{method: "turn/start", id: id, digest: "d"}, now)
		if tc.kind == "" {
			if err != nil {
				t.Fatalf("identifier at %v: %v, want admitted", tc.at.Sub(now), err)
			}
			continue
		}
		requireOperationKind(t, err, tc.kind, id, fmt.Sprint("identifier at ", tc.at.Sub(now)))
		if _, held := store.receipts[id]; held {
			t.Fatalf("rejected identifier at %v left a receipt", tc.at.Sub(now))
		}
	}
}

func TestReceiptRetentionKeepsReservationsAndDropsOutcomesAfter25Hours(t *testing.T) {
	store := emptyReceiptStore(t)
	start := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	done := operation{method: "turn/start", id: operationIDAt(start, 1), digest: "d"}
	pending := operation{method: "turn/start", id: operationIDAt(start, 2), digest: "d"}
	rec, _, err := store.reserve(done, start)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.finish(rec, emptyObject(), nil, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.reserve(pending, start); err != nil {
		t.Fatal(err)
	}
	var replay bool
	if _, replay, err = store.reserve(done, start.Add(25*time.Hour-time.Second)); err != nil || !replay {
		t.Fatalf("a succeeded receipt just before 25 hours: replay %v, error %v", replay, err)
	}
	later := start.Add(25 * time.Hour)
	if _, _, err = store.reserve(operation{method: "turn/start", id: operationIDAt(later, 3), digest: "d"}, later); err != nil {
		t.Fatal(err)
	}
	if _, held := store.receipts[done.id]; held {
		t.Fatal("a succeeded receipt outlived 25 hours")
	}
	if _, statErr := os.Stat(store.path(done.id)); !os.IsNotExist(statErr) {
		t.Fatalf("the pruned receipt file remains: %v", statErr)
	}
	_, _, err = store.reserve(pending, later)
	requireOperationKind(t, err, rpc.ErrorBusy, pending.id, "the reservation after 25 hours")
}

func TestReceiptStoreRefusesThe10001stReceiptWithoutEviction(t *testing.T) {
	store := emptyReceiptStore(t)
	now := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	for i := range 10000 {
		id := operationIDAt(now, i)
		store.receipts[id] = &receipt{OperationID: id, Method: "turn/start", Digest: "d", State: stateSucceeded, ExpiresAt: now.Add(time.Hour), charge: 100}
		store.bytes += 100
	}
	extra := operationIDAt(now, 10000)
	_, _, err := store.reserve(operation{method: "turn/start", id: extra, digest: "d"}, now)
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorLimitExceeded {
		t.Fatalf("the 10001st receipt: error %v, want limit_exceeded", err)
	}
	if len(store.receipts) != 10000 || store.bytes != 10000*100 {
		t.Fatalf("after the refusal the store holds %d receipts and %d bytes, want 10000 and 1000000", len(store.receipts), store.bytes)
	}
	if _, replay, err := store.reserve(operation{method: "turn/start", id: operationIDAt(now, 0), digest: "d"}, now); err != nil || !replay {
		t.Fatalf("the first receipt after the refusal: replay %v, error %v", replay, err)
	}
	if _, err := os.Stat(store.path(extra)); !os.IsNotExist(err) {
		t.Fatalf("the refused reservation wrote a receipt: %v", err)
	}
}
