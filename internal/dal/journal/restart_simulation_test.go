package journal

import (
	"bytes"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"testing"
)

var restartSeeds = flag.Int("journal-seeds", 8, "number of journal histories starting at seed 1")

const restartSteps = 40

type restartDisk struct {
	data     []byte
	cut      int
	failSync bool
	calls    string
}

func (d *restartDisk) Write(p []byte) (int, error) {
	d.calls += "W"
	d.data = append(d.data, p[:d.cut]...)
	if d.cut < len(p) {
		return d.cut, io.ErrShortWrite
	}
	return len(p), nil
}

func (d *restartDisk) Sync() error {
	d.calls += "S"
	if d.failSync {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type restartHistory struct {
	rng    *rand.Rand
	trace  bytes.Buffer
	data   []byte
	events [][]byte
	rows   []emitRec
	head   *sessionState
}

func (h *restartHistory) appendEvent(t *testing.T, step int, fault int) {
	t.Helper()
	ev := fmt.Appendf(nil, `{"type":"user.message", "text":"step %d"}`, step)
	batch, err := buildBatch(h.head, [][]byte{ev})
	if err != nil {
		t.Fatal(err)
	}
	disk := restartDisk{data: h.data, cut: len(batch.buf), failSync: fault == 2}
	if fault == 1 {
		disk.cut = h.rng.IntN(len(batch.buf))
	}
	err = writeAppend(&disk, batch.buf, "sim")
	fmt.Fprintf(&h.trace, "write %d %s %v %q\n", disk.cut, disk.calls, err, disk.data)
	if !writeOutcome(disk.calls, err, fault) {
		t.Fatalf("write ordering or failure reporting: %s", h.trace.Bytes())
	}
	h.data = disk.data
	if fault != 1 {
		h.events = append(h.events, ev)
	}
}

func writeOutcome(calls string, err error, fault int) bool {
	if fault == 1 {
		return calls == "W" && err != nil
	}
	return calls == "WS" && (err != nil) == (fault == 2)
}

func (h *restartHistory) crashImage(t *testing.T, fault int) ([]byte, []emitRec, uint64) {
	t.Helper()
	image := h.data
	mirror := h.rows
	var damage uint64
	if (fault == 3 || fault == 4) && len(mirror) >= 2 {
		idx := h.rng.Uint64N(uint64(len(mirror)) - 1)
		off := bytes.Index(image, h.events[idx])
		if off < 0 {
			t.Fatal("event absent before corruption")
		}
		image = bytes.Clone(image)
		image[off] = '!'
		mirror = mirror[:idx+1+h.rng.Uint64N(uint64(len(mirror))-idx)]
		if fault == 4 {
			damage = idx + 1
		}
	}
	return image, mirror, damage
}

func (h *restartHistory) restart(t *testing.T, fault int) {
	t.Helper()
	image, mirror, damage := h.crashImage(t, fault)
	want := h.events
	if damage != 0 {
		want = want[:damage-1]
	}
	fmt.Fprintf(&h.trace, "restart %q mirror=%d\n", image, len(mirror))
	scan, bad := scanJournalPrefix(image)
	err := completeJournalScan(&scan, bad, &sessIndex{head: uint64(len(mirror))}, func(seq uint64) (fetchResult, error) {
		row := mirror[seq-1]
		if damage != 0 && seq == uint64(len(mirror)) {
			row.hash = "invalid"
		}
		fmt.Fprintf(&h.trace, "fetch %d %s %q\n", seq, row.hash, row.ev)
		return fetchResult{ev: row.ev, hash: row.hash, ok: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	head := sessionHeadFromScan("sim", &scan)
	state := stateOf(reconcileResult{head: head, lastHash: scan.lastHash})
	fmt.Fprintf(&h.trace, "result %+v %q %v\n", head, scan.rebuilt, scan.emits)
	if violation := restartViolation(scan.emits, want, state, damage); violation != "" {
		t.Fatalf("%s: %s", violation, h.trace.Bytes())
	}
	if damage != 0 {
		h.checkReadOnly(t, state)
		return
	}
	h.head, h.rows, h.data = state, scan.emits, scan.rebuilt
}

func (h *restartHistory) checkReadOnly(t *testing.T, state *sessionState) {
	t.Helper()
	store := Store{sessions: map[string]*sessionState{"sim": state}}
	seq, err := store.Append(t.Context(), "sim")
	fmt.Fprintf(&h.trace, "append %d %v\n", seq, err)
	if !rejectsDamage(err, state.damagedSeq) {
		t.Fatalf("damaged append: %s", h.trace.Bytes())
	}
}

func rejectsDamage(err error, seq uint64) bool {
	return err != nil && err.Error() == fmt.Sprintf("journal: thread sim is damaged at seq %d", seq)
}

func restartViolation(rows []emitRec, want [][]byte, state *sessionState, damage uint64) string {
	if state.damagedSeq != damage || state.damaged != (damage != 0) {
		return "damage boundary"
	}
	if len(rows) != len(want) || state.seq != uint64(len(want)) {
		return "lost prefix"
	}
	for i, row := range rows {
		if row.seq != uint64(i)+1 {
			return "sequence gap"
		}
		if !bytes.Equal(row.ev, want[i]) {
			return "lost prefix"
		}
	}
	return ""
}

func simulateRestarts(t *testing.T, seed uint64) [sha256.Size]byte {
	t.Helper()
	h := restartHistory{rng: rand.New(rand.NewPCG(seed, 0)), head: &sessionState{hash: genesisPrev}}
	for step := range restartSteps {
		fault := 0
		if step < restartSteps*4/5 {
			fault = h.rng.IntN(6)
		}
		fmt.Fprintf(&h.trace, "seed=%d tick=%d fault=%d\n", seed, step, fault)
		if fault < 3 || fault == 5 {
			h.appendEvent(t, step, fault)
		}
		h.restart(t, fault)
	}
	return sha256.Sum256(h.trace.Bytes())
}

func TestJournalRestartSimulation(t *testing.T) {
	first := simulateRestarts(t, 1)
	replay := simulateRestarts(t, 1)
	t.Logf("seed 1 hashes %x %x", first, replay)
	if first != replay {
		t.Fatal("nondeterministic restart trace")
	}
	for seed := 2; seed <= *restartSeeds; seed++ {
		t.Logf("seed %d hash %x", seed, simulateRestarts(t, uint64(seed)))
	}
}

func TestRestartOracleViolations(t *testing.T) {
	want := [][]byte{[]byte("original")}
	state := &sessionState{seq: 1}
	if writeOutcome("W", nil, 0) || writeOutcome("WS", nil, 2) {
		t.Error("accepted missing sync or hidden failure")
	}
	if restartViolation([]emitRec{{seq: 2, ev: want[0]}}, want, state, 0) != "sequence gap" {
		t.Error("accepted gap")
	}
	if restartViolation([]emitRec{{seq: 1, ev: []byte("modified")}}, want, state, 0) != "lost prefix" {
		t.Error("accepted altered event")
	}
	if restartViolation(nil, nil, state, 2) != "damage boundary" {
		t.Error("accepted missing damage")
	}
	if rejectsDamage(nil, 2) {
		t.Error("accepted writable damaged thread")
	}
}
