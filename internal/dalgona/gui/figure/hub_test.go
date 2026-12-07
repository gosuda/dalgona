package figure

import "testing"

func testHub(limit int) (*Hub, *PixelLedger) {
	ledger := NewPixelLedger(limit)
	return &Hub{Supervisor: &Supervisor{pixels: NewPixelCache(ledger)}, results: map[string]Outcome{}}, ledger
}

func tiledOutcome(key string, tiles int) Outcome {
	l := &List{Width: 1, Height: 1}
	for range tiles {
		l.Tiles = append(l.Tiles, Tile{Width: 1, Height: 1, Pix: make([]byte, 4)})
	}
	return Outcome{Key: key, List: l}
}

func TestHubChargesFigureTilesToTheSharedPixelLedger(t *testing.T) {
	h, ledger := testHub(12)
	h.publish(tiledOutcome("a", 1))
	h.publish(tiledOutcome("b", 1))
	if ledger.Used() != 8 {
		t.Fatalf("two figures of one 4-byte tile each charge %d bytes, want 8", ledger.Used())
	}
	thumbnailGone := false
	if err := ledger.Charge("thumbnail", 4, func() { thumbnailGone = true }); err != nil {
		t.Fatal(err)
	}
	if !h.Holds("a") {
		t.Fatal("the hub lost a figure that fits the budget")
	}
	h.publish(tiledOutcome("c", 1))
	if _, ok := h.Result("b"); ok {
		t.Fatal("the least recently used figure kept its pixels past the 12-byte budget")
	}
	_, a := h.Result("a")
	_, c := h.Result("c")
	if !a || !c || thumbnailGone || ledger.Used() != 12 {
		t.Fatalf("after the eviction a=%v c=%v thumbnail evicted=%v used=%d; want a, c and the thumbnail at 12 bytes", a, c, thumbnailGone, ledger.Used())
	}
}

func TestHubDischargesReplacedAndOversizedFigures(t *testing.T) {
	h, ledger := testHub(12)
	h.publish(tiledOutcome("a", 2))
	h.publish(Outcome{Key: "a", Err: fail(FailureInvalid, "the source changed")})
	if ledger.Used() != 0 {
		t.Fatalf("a failure that replaced a tiled figure left %d bytes charged", ledger.Used())
	}
	h.publish(tiledOutcome("big", 4))
	o, ok := h.Result("big")
	if !ok || o.Err == nil || o.Err.Code != FailureLimit || o.List != nil || ledger.Used() != 0 {
		t.Fatalf("a 16-byte figure in a 12-byte budget gave %+v with %d bytes charged; want a limit failure and no pixels", o, ledger.Used())
	}
}

func TestHubDischargesFiguresDroppedByTheOutcomeLimit(t *testing.T) {
	h, ledger := testHub(1 << 20)
	for i := range outcomeLimit + 1 {
		h.publish(tiledOutcome(string(rune('A'+i)), 1))
	}
	if _, ok := h.Result("A"); ok || ledger.Used() != 4*outcomeLimit {
		t.Fatalf("after %d figures the first is held=%v and %d bytes are charged; want it dropped and %d bytes", outcomeLimit+1, ok, ledger.Used(), 4*outcomeLimit)
	}
}
