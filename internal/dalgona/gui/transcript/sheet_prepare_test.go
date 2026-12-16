//go:build gui

package transcript

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

var prepareThread = state.ThreadKey{Endpoint: "local", Thread: "t1"}

func TestBodyTextMemoFollowsAppend(t *testing.T) {
	l := newLoader()
	l.begin(state.Snapshot{}.View())
	b := l.wantRef(prepareThread, state.ItemKey{Turn: "u1", Item: "i1"}, loaderRef("output", 5), false)
	l.consume(b, state.ContentPage{Total: 5, Next: 3, Data: []byte("hel")})
	if got := b.text(); got != "hel" {
		t.Fatalf("text = %q, want hel", got)
	}
	l.consume(b, state.ContentPage{Total: 5, Next: 5, Data: []byte("lo")})
	if got := b.text(); got != "hello" {
		t.Fatalf("text memo served %q after the append, want hello", got)
	}
}

func TestBodyTextMemoFollowsEviction(t *testing.T) {
	l := newLoader()
	l.begin(state.Snapshot{}.View())
	b := l.wantRef(prepareThread, state.ItemKey{Turn: "u1", Item: "i1"}, loaderRef("output", 6), false)
	l.consume(b, state.ContentPage{Total: 6, Next: 3, Data: []byte("abc")})
	if got := b.text(); got != "abc" {
		t.Fatalf("text = %q, want abc", got)
	}
	l.presented = document.ResidentSourceBudget
	l.evict()
	l.presented = 0
	if len(b.data) != 0 {
		t.Fatal("eviction kept the body data")
	}
	l.consume(b, state.ContentPage{Total: 6, Next: 3, Data: []byte("xyz")})
	if got := b.text(); got != "xyz" {
		t.Fatalf("text memo served %q after eviction refilled the body, want xyz", got)
	}
}

func TestBodyTextMemoFollowsPromote(t *testing.T) {
	const total = inlineLimit + 1024
	l := newLoader()
	l.begin(state.Snapshot{}.View())
	b := l.wantRef(prepareThread, state.ItemKey{Turn: "u1", Item: "i1"}, loaderRef("output", total), false)
	tail := strings.Repeat("t", tailKeep)
	l.consume(b, state.ContentPage{Total: total, Next: total, Data: []byte(tail)})
	if got := b.text(); got != tail {
		t.Fatalf("tail text is %d bytes, want %d", len(got), len(tail))
	}
	l.promote(b)
	if got := b.text(); got != "" {
		t.Fatalf("text after promote is %d bytes, want none until the full body reloads", len(got))
	}
	l.consume(b, state.ContentPage{Total: total, Next: 3, Data: []byte("abc")})
	if got := b.text(); got != "abc" {
		t.Fatalf("text memo served %q after promote restarted the body, want abc", got)
	}
}

func TestReaderTailStaysOnItsField(t *testing.T) {
	l := newLoader()
	l.begin(state.Snapshot{}.View())
	item := tailItem("output", "tail", []rpc.ContentReference{loaderRef("output", 4), loaderRef("error", 4)})
	r := reader{loader: l, thread: prepareThread, item: item}
	if got := r.text("output"); got.text != "tail" {
		t.Fatalf("output text = %q, want the live tail", got.text)
	}
	if got := r.text("error"); got.text != "" {
		t.Fatalf("error text = %q; the live tail of output leaked into error", got.text)
	}
	if got := r.text("arguments"); got.text != "" || !got.absent {
		t.Fatalf("unreferenced field text = %q absent=%v; the live tail leaked into it", got.text, got.absent)
	}
}

func TestBodyProgressChangesRowSignature(t *testing.T) {
	l := newLoader()
	l.begin(state.Snapshot{}.View())
	b := l.wantRef(prepareThread, state.ItemKey{Turn: "u1", Item: "i1"}, loaderRef("output", 6), false)
	r := &row{touched: []*body{b}}
	r.prep.bodies = r.snapshotBodies()
	if !r.bodiesUnchanged() {
		t.Fatal("an unchanged body reads as changed")
	}
	l.consume(b, state.ContentPage{Total: 6, Next: 3, Data: []byte("abc")})
	if r.bodiesUnchanged() {
		t.Fatal("row signature ignored body progress; the sheet would keep waiting for bytes it already has")
	}
}

func TestRowInputsCoverTailAndRevision(t *testing.T) {
	tr := &Transcript{}
	p := newPane(prepareThread)
	r := &row{entry: Entry{Kind: KindAssistant, Item: tailItem("text", "a", nil)}}
	before := r.inputsFor(tr, p)
	r.entry.Item.Tail = []byte("b")
	if r.inputsFor(tr, p) == before {
		t.Fatal("a tail replaced at equal length keeps the row signature; the row would show stale text")
	}
	before = r.inputsFor(tr, p)
	r.entry.Item.Header.ItemRevision = "rev-2"
	if r.inputsFor(tr, p) == before {
		t.Fatal("an item revision change keeps the row signature")
	}
}

func checkTailDelta(t *testing.T, h *harness, p *pane) {
	t.Helper()
	h.d.event(h.key.Thread, "item/started", map[string]any{"turnId": "u1", "item": h.d.header("n1", rpc.KindAgent, nil)})
	h.d.event(h.key.Thread, "item/agentMessage/delta", map[string]any{"turnId": "u1", "itemId": "n1", "delta": "alpha"})
	h.settle()
	h.d.event(h.key.Thread, "item/agentMessage/delta", map[string]any{"turnId": "u1", "itemId": "n1", "delta": " beta"})
	h.settle()
	if r := p.rows[identity(h.key, "u1", "n1")]; r == nil || r.doc == nil || !strings.Contains(r.doc.Source(), "alpha beta") {
		t.Fatal("a tail delta did not reach its row: the row kept a stale sheet")
	}
}

func TestChangedRowShowsNewContentWhileNeighboursStay(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("i1", rpc.KindAgent, nil, fieldData{name: "text", data: "first"}),
			d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: "second"}),
		)}
	}, func(t *testing.T, h *harness) {
		h.settle()
		p := h.tr.panes[h.key]
		neighbour := p.rows[identity(h.key, "u1", "i1")]
		if neighbour == nil || !neighbour.current {
			t.Fatal("the neighbour row did not settle before the change")
		}
		neighbourDoc := neighbour.doc
		checkTailDelta(t, h, p)
		item := h.d.turns[0].Items[1]
		item.ItemRevision += "-updated"
		h.d.mu.Lock()
		item.Contents = []rpc.ContentReference{h.d.ref("i2-updated", "text", "utf8", []byte("replacement"))}
		h.d.mu.Unlock()
		h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": "u1", "item": item})
		h.settle()
		changed := p.rows[identity(h.key, "u1", "i2")]
		if changed == nil || changed.doc == nil || changed.doc.Source() != "replacement" {
			t.Fatal("a revision change did not reach its row")
		}
		if neighbour.doc != neighbourDoc || !neighbour.current {
			t.Fatal("a neighbouring row was re-prepared by another row's change")
		}
	})
}

func steadyTurns(d *daemon) []rpc.HistoryTurn {
	turns := make([]rpc.HistoryTurn, 0, 120)
	for i := range 120 {
		id := fmt.Sprintf("u%03d", i)
		turns = append(turns, frozenTurn(id, rpc.StatusCompleted, d.header(id+"-a", rpc.KindAgent, nil, fieldData{name: "text", data: "reply " + id})))
	}
	return turns
}

func TestSteadyFramesBuildNoEligibleSheets(t *testing.T) {
	withTranscript(t, steadyTurns, func(t *testing.T, h *harness) {
		h.settle()
		frames := 0
		for quiet := 0; quiet < 3; {
			if frames >= 300 {
				t.Fatal("the thread never reached a steady state")
			}
			before := h.tr.eligiblePrepares
			h.frame()
			frames++
			if h.tr.eligiblePrepares == before {
				quiet++
			} else {
				quiet = 0
			}
		}
		before := h.tr.eligiblePrepares
		for range 20 {
			h.frame()
		}
		if got := h.tr.eligiblePrepares - before; got != 0 {
			t.Fatalf("20 steady frames rebuilt %d unchanged sheets; want 0", got)
		}
	})
}

func TestCommandTailNeverStartsInsideARuneOrEscape(t *testing.T) {
	for _, token := range []string{"한", "𝄞", "\x1b[31m", "\x1b]8;;https://example.test\x1b\\"} {
		for cut := 1; cut < len(token); cut++ {
			want := strings.Repeat("x", tailKeep-len(token)+cut)
			item := tailItem("aggregatedOutput", token+want, nil)
			read := reader{loader: newLoader(), thread: prepareThread, item: item}
			got := read.output("aggregatedOutput")
			if got.text != want {
				t.Fatalf("cut %d in %q: got %d bytes starting %.20q, want %d intact bytes", cut, token, len(got.text), got.text, len(want))
			}
		}
	}
}
