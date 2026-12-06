package rpcserver

import (
	"bytes"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func requireCursorKind(t *testing.T, err error, kind rpc.ErrorKind, cursor replayCursor) {
	t.Helper()
	if kind == "" {
		if err != nil {
			t.Fatalf("cursor %+v: %v, want accepted", cursor, err)
		}
		return
	}
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != kind {
		t.Fatalf("cursor %+v: error %v, want %s", cursor, err, kind)
	}
}

func TestTerminalReadRejectsInconsistentCursorPairs(t *testing.T) {
	output := &outputRing{}
	output.append(bytes.Repeat([]byte("a"), 100))
	resizes := &resizeRing{}
	resizes.append(10, 80, 24)
	resizes.append(50, 100, 30)
	cases := []struct {
		cursor replayCursor
		kind   rpc.ErrorKind
	}{
		{replayCursor{offset: 0, ordinal: 0}, ""},
		{replayCursor{offset: 10, ordinal: 0}, ""},
		{replayCursor{offset: 10, ordinal: 1}, ""},
		{replayCursor{offset: 50, ordinal: 1}, ""},
		{replayCursor{offset: 100, ordinal: 2}, ""},
		{replayCursor{offset: 9, ordinal: 1}, rpc.ErrorInvalidParams},
		{replayCursor{offset: 11, ordinal: 0}, rpc.ErrorInvalidParams},
		{replayCursor{offset: 51, ordinal: 1}, rpc.ErrorInvalidParams},
		{replayCursor{offset: 101, ordinal: 2}, rpc.ErrorInvalidParams},
		{replayCursor{offset: 50, ordinal: 3}, rpc.ErrorInvalidParams},
	}
	for _, tc := range cases {
		requireCursorKind(t, resizes.validate(tc.cursor, output), tc.kind, tc.cursor)
	}
	trimmed := &outputRing{buf: bytes.Repeat([]byte("a"), 50), start: 50}
	requireCursorKind(t, resizes.validate(replayCursor{offset: 49, ordinal: 0}, trimmed), rpc.ErrorReplayGap, replayCursor{offset: 49})
}

func TestTerminalResizeRingKeepsTheNewest1024AndItsBoundary(t *testing.T) {
	output := &outputRing{}
	output.append(bytes.Repeat([]byte("a"), 2000))
	resizes := &resizeRing{}
	for offset := uint64(1); offset <= 1025; offset++ {
		resizes.append(offset, 80, 24)
	}
	if len(resizes.records) != 1024 || resizes.records[0].ordinal != 2 || resizes.latest() != 1025 {
		t.Fatalf("ring holds %d records from ordinal %d to %d, want 1024 from 2 to 1025", len(resizes.records), resizes.records[0].ordinal, resizes.latest())
	}
	boundary := replayCursor{offset: 1, ordinal: 1}
	requireCursorKind(t, resizes.validate(boundary, output), "", boundary)
	requireCursorKind(t, resizes.validate(replayCursor{offset: 1, ordinal: 0}, output), rpc.ErrorReplayGap, replayCursor{offset: 1})
	requireCursorKind(t, resizes.validate(replayCursor{offset: 0, ordinal: 0}, output), rpc.ErrorReplayGap, replayCursor{})
	requireCursorKind(t, resizes.validate(replayCursor{offset: 3, ordinal: 1}, output), rpc.ErrorInvalidParams, replayCursor{offset: 3, ordinal: 1})
	requireCursorKind(t, resizes.validate(replayCursor{offset: 0, ordinal: 1}, output), rpc.ErrorInvalidParams, replayCursor{ordinal: 1})
	page, err := assemblePage(output, resizes, boundary, 16<<10)
	if err != nil {
		t.Fatal(err)
	}
	got := [6]uint64{uint64(len(page.resizes)), page.resizes[0].ordinal, page.ordinal, page.offset, page.next, uint64(len(page.data))}
	if got != [6]uint64{64, 2, 65, 1, 66, 65} {
		t.Fatalf("page from the boundary = %d resizes from %d to %d, bytes %d..%d (%d), want 64 resizes 2..65 and bytes 1..66", got[0], got[1], got[2], got[3], got[4], got[5])
	}
}
