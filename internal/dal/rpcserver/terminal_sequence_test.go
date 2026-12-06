package rpcserver

import (
	"io"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func (w leaseWriter) accepts(seq int, data string) {
	w.h.t.Helper()
	acked, err := w.write(seq, data)
	if err != nil || acked != strconv.Itoa(seq) {
		w.h.t.Fatalf("write %d %q acknowledged %q, %v; want sequence %d", seq, data, acked, err, seq)
	}
}

func (w leaseWriter) refuses(seq int, data string, want rpc.ErrorKind) {
	w.h.t.Helper()
	_, err := w.write(seq, data)
	refusedWith(w.h.t, err, want)
}

func (w leaseWriter) refusesResize(seq, columns int, want rpc.ErrorKind) {
	w.h.t.Helper()
	_, err := w.resize(seq, columns, 30)
	refusedWith(w.h.t, err, want)
}

func (w leaseWriter) resizes(seq, columns int, want terminalResizedWire) {
	w.h.t.Helper()
	acked, err := w.resize(seq, columns, 30)
	if err != nil || acked != want {
		w.h.t.Fatalf("resize %d to %d columns acknowledged %+v, %v; want %+v", seq, columns, acked, err, want)
	}
}

func TestTerminalInputSequenceFollowsTheRetainedLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		w := h.writer()
		w.refuses(0, "zero", rpc.ErrorInvalidParams)
		w.refuses(2, "early", rpc.ErrorOperationConflict)
		var sent []string
		for seq := 1; seq <= 257; seq++ {
			payload := "input-" + strconv.Itoa(seq) + ";"
			w.accepts(seq, payload)
			sent = append(sent, payload)
		}
		w.accepts(257, "input-257;")
		w.accepts(2, "input-2;")
		w.refuses(2, "changed", rpc.ErrorOperationConflict)
		w.refuses(1, "input-1;", rpc.ErrorExpired)
		w.refuses(259, "gap", rpc.ErrorOperationConflict)
		if got := h.proc.writes(); !slices.Equal(got, sent) {
			t.Fatalf("PTY received %d writes ending %q, want each of the 257 payloads once in order", len(got), got[max(len(got)-3, 0):])
		}
		h.finish()
	})
}

func TestTerminalPendingInputDuplicateIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		w := h.writer()
		release := make(chan struct{})
		h.proc.script(func(b []byte) (int, error) {
			<-release
			return len(b), nil
		}, nil)
		settled := make(chan error, 1)
		go func() {
			_, err := w.write(1, "held")
			settled <- err
		}()
		synctest.Wait()
		w.refuses(1, "held", rpc.ErrorBusy)
		w.refuses(1, "other", rpc.ErrorOperationConflict)
		close(release)
		if err := <-settled; err != nil {
			t.Fatalf("held write failed: %v", err)
		}
		w.accepts(1, "held")
		if got := h.proc.writes(); !slices.Equal(got, []string{"held"}) {
			t.Fatalf("PTY received %q, want the held payload once", got)
		}
		h.finish()
	})
}

func TestTerminalResizeSequenceAppendsOneRecordPerAcceptedResize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		w := h.writer()
		w.refusesResize(0, 100, rpc.ErrorInvalidParams)
		w.refusesResize(2, 100, rpc.ErrorOperationConflict)
		first := terminalResizedWire{AcceptedSeq: "1", Ordinal: "1", Offset: "0", Columns: 100, Rows: 30}
		w.resizes(1, 100, first)
		w.resizes(1, 100, first)
		w.refusesResize(1, 101, rpc.ErrorOperationConflict)
		w.refusesResize(3, 100, rpc.ErrorOperationConflict)
		second := terminalResizedWire{AcceptedSeq: "2", Ordinal: "2", Offset: "0", Columns: 22, Rows: 30}
		for seq := 2; seq <= 257; seq++ {
			ordinal := strconv.Itoa(seq)
			w.resizes(seq, 20+seq%200, terminalResizedWire{AcceptedSeq: ordinal, Ordinal: ordinal, Offset: "0", Columns: 20 + seq%200, Rows: 30})
		}
		w.resizes(2, 22, second)
		w.refusesResize(2, 23, rpc.ErrorOperationConflict)
		w.refusesResize(1, 100, rpc.ErrorExpired)
		w.refusesResize(259, 100, rpc.ErrorOperationConflict)
		sized := h.proc.resizes()
		if len(sized) != 257 || sized[0] != [2]int{100, 30} || sized[1] != [2]int{22, 30} || sized[256] != [2]int{77, 30} {
			t.Fatalf("PTY received %d resizes, want each of the 257 accepted sizes once", len(sized))
		}
		if records := collectResizeRecords(t, h, "257"); len(records) != 257 || records[0].Columns != 100 || records[256].Ordinal != "257" {
			t.Fatalf("replay holds %d resize records, want one record for each of the 257 accepted resizes", len(records))
		}
		h.finish()
	})
}

func collectResizeRecords(t *testing.T, h *leaseHarness, last string) []terminalResizeWire {
	t.Helper()
	var records []terminalResizeWire
	for ordinal := "0"; ordinal != last; {
		page, err := h.read("0", ordinal)
		if err != nil || len(page.Resizes) == 0 {
			t.Fatalf("read after resize %s returned %d records, %v", ordinal, len(page.Resizes), err)
		}
		records = append(records, page.Resizes...)
		ordinal = page.ResizeOrdinal
	}
	return records
}

type uncertainCase struct {
	name       string
	provoke    func(t *testing.T, h *leaseHarness)
	nextInput  int
	nextResize int
}

func shortWrite(b []byte) (int, error) { return len(b) - 1, nil }

func unprovenWrite(b []byte) (int, error) { return len(b), io.ErrClosedPipe }

func provokeByWrite(write func([]byte) (int, error)) func(*testing.T, *leaseHarness) {
	return func(t *testing.T, h *leaseHarness) {
		t.Helper()
		h.proc.script(write, nil)
		h.writer().refuses(1, "abc", rpc.ErrorUnknownOutcome)
		h.writer().refuses(1, "abc", rpc.ErrorUnknownOutcome)
		if got := h.proc.writes(); !slices.Equal(got, []string{"abc"}) {
			t.Fatalf("PTY received %q, want one attempt and no replay of the uncertain write", got)
		}
	}
}

func provokeByResize(t *testing.T, h *leaseHarness) {
	t.Helper()
	h.proc.script(nil, io.ErrClosedPipe)
	h.writer().refusesResize(1, 100, rpc.ErrorUnknownOutcome)
	h.writer().refusesResize(1, 100, rpc.ErrorUnknownOutcome)
	if got := h.proc.resizes(); !slices.Equal(got, [][2]int{{100, 30}}) {
		t.Fatalf("PTY received resizes %v, want one attempt and no replay of the unconfirmed resize", got)
	}
}

func provokeByAutomaticReply(t *testing.T, h *leaseHarness) {
	t.Helper()
	h.proc.script(shortWrite, nil)
	h.proc.output <- []byte("\x1b[c")
	synctest.Wait()
	if got := h.proc.writes(); !slices.Equal(got, []string{"\x1b[?1;2c"}) {
		t.Fatalf("PTY received %q, want the device-attributes reply once", got)
	}
}

func TestTerminalUnprovenInputLeavesTheTerminalUncertain(t *testing.T) {
	cases := []uncertainCase{
		{"partial write", provokeByWrite(shortWrite), 2, 1},
		{"unproven write", provokeByWrite(unprovenWrite), 2, 1},
		{"unconfirmed resize", provokeByResize, 1, 2},
		{"partial automatic reply", provokeByAutomaticReply, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				proc := newScriptedTerminal()
				proc.onSignal = func(runner.Signal) { proc.end(0) }
				h := newLeaseHarness(t, proc)
				tc.provoke(t, h)
				h.proc.script(nil, nil)
				writes, resizes := len(proc.writes()), len(proc.resizes())
				checkUncertainIsVisible(t, h)
				peer := checkUncertainRefusesInput(t, h, tc)
				if len(proc.writes()) != writes || len(proc.resizes()) != resizes {
					t.Fatalf("uncertain terminal dispatched to the PTY: writes %q, resizes %v", proc.writes(), proc.resizes())
				}
				checkUncertainTerminalCloses(t, h, peer)
			})
		})
	}
}

func checkUncertainIsVisible(t *testing.T, h *leaseHarness) {
	t.Helper()
	page, err := h.read("0", "0")
	if err != nil || page.Status.InputState != inputUncertain {
		t.Fatalf("read reports inputState %q, %v; want uncertain", page.Status.InputState, err)
	}
	if len(page.Resizes) != 0 || page.ResizeOrdinal != "0" {
		t.Fatalf("read holds resize records %+v at ordinal %s, want no published resize", page.Resizes, page.ResizeOrdinal)
	}
	checkUncertainOnListAndAttach(t, h)
}

func checkUncertainOnListAndAttach(t *testing.T, h *leaseHarness) {
	t.Helper()
	entry, listed := h.term.listing(leaseIdentity)
	list, err := decodeResult[terminalListWire](rpc.Marshal(terminalListings{entry}))
	if !listed || err != nil || list.Terminals[0].Status.InputState != inputUncertain {
		t.Fatalf("list reports %+v, %v; want the terminal with inputState uncertain", list, err)
	}
	viewer, err := h.attach(nativeServer(h.host), leaseIdentity, accessRead, "")
	if err != nil || viewer.Status.InputState != inputUncertain {
		t.Fatalf("attach reports inputState %q, %v; want uncertain", viewer.Status.InputState, err)
	}
	if viewer.Checkpoint.Columns != 80 || viewer.Checkpoint.Rows != 24 {
		t.Fatalf("checkpoint is %dx%d, want the last committed 80x24", viewer.Checkpoint.Columns, viewer.Checkpoint.Rows)
	}
}

func checkUncertainRefusesInput(t *testing.T, h *leaseHarness, tc uncertainCase) *server {
	t.Helper()
	h.writer().refuses(tc.nextInput, "next", rpc.ErrorUnavailable)
	h.writer().refusesResize(tc.nextResize, 90, rpc.ErrorUnavailable)
	peer := nativeServer(h.host)
	resumed, err := h.attach(peer, leaseIdentity, accessWrite, h.lease)
	if err != nil || resumed.Attachment.WriterLease != h.lease || resumed.Status.InputState != inputUncertain {
		t.Fatalf("reconnect returned lease %q inputState %q, %v; want the same lease and uncertain", resumed.Attachment.WriterLease, resumed.Status.InputState, err)
	}
	reconnected := leaseWriter{h: h, s: peer, lease: h.lease}
	reconnected.refuses(tc.nextInput, "next", rpc.ErrorUnavailable)
	reconnected.refusesResize(tc.nextResize, 90, rpc.ErrorUnavailable)
	if status := h.term.detach(peer, resumed.Attachment.AttachmentID); status != "detached" {
		t.Fatalf("detach of the resumed writer = %q", status)
	}
	fresh, err := h.attach(peer, leaseIdentity, accessWrite, "")
	if err != nil || fresh.Attachment.WriterLease == "" || fresh.Attachment.WriterLease == h.lease || fresh.Status.InputState != inputUncertain {
		t.Fatalf("new writer got lease %q inputState %q, %v; want a different lease and uncertain", fresh.Attachment.WriterLease, fresh.Status.InputState, err)
	}
	replacement := leaseWriter{h: h, s: peer, lease: fresh.Attachment.WriterLease}
	replacement.refuses(1, "fresh", rpc.ErrorUnavailable)
	replacement.refusesResize(1, 90, rpc.ErrorUnavailable)
	return peer
}

func checkUncertainTerminalCloses(t *testing.T, h *leaseHarness, owner *server) {
	t.Helper()
	closed, err := decodeResult[struct {
		Status terminalStatusWire `json:"status"`
	}](h.callAs(owner, (*server).terminalClose, map[string]any{"terminalId": h.term.id}))
	if err != nil || closed.Status.State != terminalClosed || closed.Status.InputState != inputClosed {
		t.Fatalf("close returned %+v, %v; want a closed terminal", closed.Status, err)
	}
	time.Sleep(terminalRetention)
}

func TestTerminalWriterLeaseStaysReservedUntilItsLeaseExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		h.writer().accepts(1, "one")
		peer := nativeServer(h.host)
		viewer, err := h.attach(peer, leaseIdentity, accessRead, "")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		if _, err = h.readAs(peer, viewer.Attachment.AttachmentID, "0", "0"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(9 * time.Second)
		_, err = h.attach(peer, leaseIdentity, accessWrite, "")
		refusedWith(t, err, rpc.ErrorBusy)
		leaseWriter{h: h, s: peer, lease: h.lease}.refuses(2, "two", rpc.ErrorPermissionDenied)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		_, err = h.attach(peer, leaseIdentity, accessWrite, h.lease)
		refusedWith(t, err, rpc.ErrorExpired)
		successor, err := h.attach(peer, leaseIdentity, accessWrite, "")
		if err != nil || successor.Attachment.WriterLease == "" || successor.Attachment.WriterLease == h.lease || successor.Attachment.AcceptedInputSeq != "0" {
			t.Fatalf("successor after expiry got %+v, %v; want a new lease that starts at sequence 0", successor.Attachment, err)
		}
		h.writer().refuses(2, "two", rpc.ErrorPermissionDenied)
		h.finish()
	})
}

func TestTerminalAttachAndListMatchEveryIdentityField(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		foreign := map[string]terminalIdentity{
			"thread":   {threadID: "other", runnerID: "local", bindingRevision: "1", root: "/work"},
			"runner":   {threadID: "thread", runnerID: "box", bindingRevision: "1", root: "/work"},
			"revision": {threadID: "thread", runnerID: "local", bindingRevision: "2", root: "/work"},
			"root":     {threadID: "thread", runnerID: "local", bindingRevision: "1", root: "/work/sub"},
		}
		for field, identity := range foreign {
			checkForeignIdentity(t, h, field, identity)
		}
		if _, listed := h.term.listing(leaseIdentity); !listed {
			t.Error("list for the terminal's own identity omits it")
		}
		if _, err := h.attach(h.s, leaseIdentity, accessRead, ""); err != nil {
			t.Error("attach with the terminal's own identity failed:", err)
		}
		h.finish()
	})
}

func checkForeignIdentity(t *testing.T, h *leaseHarness, field string, identity terminalIdentity) {
	t.Helper()
	for _, access := range []string{accessRead, accessWrite} {
		_, err := h.attach(h.s, identity, access, h.lease)
		if got := nativeKindOf(t, err); got != rpc.ErrorNotFound {
			t.Errorf("%s attach with another %s returned %s, want not_found", access, field, got)
		}
	}
	if _, listed := h.term.listing(identity); listed {
		t.Errorf("list for another %s exposes the terminal", field)
	}
}

func TestTerminalAutomaticReplyReachesThePTYOnceWithoutAnInputSequence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		h.proc.output <- []byte("\x1b[c")
		synctest.Wait()
		reply := "\x1b[?1;2c"
		if got := h.proc.writes(); !slices.Equal(got, []string{reply}) {
			t.Fatalf("PTY received %q after the query, want one device-attributes reply", got)
		}
		peer := nativeServer(h.host)
		viewer, err := h.attach(peer, leaseIdentity, accessRead, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.readAs(peer, viewer.Attachment.AttachmentID, "0", "0"); err != nil {
			t.Fatal(err)
		}
		if _, err = h.call((*server).terminalCheckpointOpen, map[string]any{"terminalId": h.term.id, "attachmentId": h.att}); err != nil {
			t.Fatal(err)
		}
		resumed, err := h.attach(peer, leaseIdentity, accessWrite, h.lease)
		if err != nil || resumed.Attachment.AcceptedInputSeq != "0" {
			t.Fatalf("reconnected writer reports acceptedInputSeq %q, %v; want 0", resumed.Attachment.AcceptedInputSeq, err)
		}
		leaseWriter{h: h, s: peer, lease: h.lease}.accepts(1, "x")
		h.proc.output <- []byte("more")
		synctest.Wait()
		if got := h.proc.writes(); !slices.Equal(got, []string{reply, "x"}) {
			t.Fatalf("PTY received %q, want the reply once and then input 1", got)
		}
		h.finish()
	})
}

func TestTerminalEvictedResizeRecordGivesReplayGapAndCheckpointRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLeaseHarness(t, newScriptedTerminal())
		h.proc.output <- []byte("ab")
		synctest.Wait()
		evictFirstResize(t, h)
		_, err := h.read("0", "0")
		refusedWith(t, err, rpc.ErrorReplayGap)
		_, err = h.read("2", "0")
		refusedWith(t, err, rpc.ErrorReplayGap)
		cp := refreshCheckpoint(t, h)
		if cp.NextOffset != "2" || cp.ResizeOrdinal != "1025" || cp.Columns != 45 || cp.Rows != 30 {
			t.Fatalf("checkpoint %+v, want byte 2, resize ordinal 1025 and 45x30", cp)
		}
		h.proc.output <- []byte("cd")
		synctest.Wait()
		page, err := h.read(cp.NextOffset, cp.ResizeOrdinal)
		if err != nil || page.Next != "4" || len(page.Resizes) != 0 || page.ResizeOrdinal != "1025" {
			t.Fatalf("read from the checkpoint cursors %+v, %v; want bytes 2..4 and no resize", page, err)
		}
		h.finish()
	})
}

func evictFirstResize(t *testing.T, h *leaseHarness) {
	t.Helper()
	w := h.writer()
	for seq := 1; seq <= 1025; seq++ {
		if _, err := w.resize(seq, 20+seq%200, 30); err != nil {
			t.Fatalf("resize %d: %v", seq, err)
		}
	}
}

func refreshCheckpoint(t *testing.T, h *leaseHarness) terminalCheckpointWire {
	t.Helper()
	refreshed, err := decodeResult[struct {
		Checkpoint terminalCheckpointWire `json:"checkpoint"`
	}](h.call((*server).terminalCheckpointOpen, map[string]any{"terminalId": h.term.id, "attachmentId": h.att}))
	if err != nil {
		t.Fatal(err)
	}
	return refreshed.Checkpoint
}
