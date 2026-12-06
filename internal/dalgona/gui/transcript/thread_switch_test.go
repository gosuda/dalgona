//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func (h *harness) open(thread string) {
	h.t.Helper()
	h.d.mu.Lock()
	h.d.thread = thread
	h.d.mu.Unlock()
	h.key = state.ThreadKey{Endpoint: "local", Thread: thread}
	h.d.owner.Submit(state.OpenView{Window: "w1", Thread: h.key})
	h.settle()
}

func TestReopeningAThreadFollowsItsEnd(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		first := h.key
		h.scroll(-400)
		p := h.tr.panes[first]
		if p.vp.Following() || !p.sel.Anchored {
			t.Fatalf("scrolling 400 dp up left following %v anchored %v", p.vp.Following(), p.sel.Anchored)
		}
		h.open("t2")
		if other := h.tr.panes[h.key]; other == nil || other == p || !other.vp.Following() {
			t.Fatalf("the second thread has pane %p beside %p", other, p)
		}
		h.open(first.Thread)
		if h.tr.panes[first] != p {
			t.Fatal("the first thread lost its pane")
		}
		checkFollowsEnd(t, h, p)
	})
}

func checkFollowsEnd(t *testing.T, h *harness, p *pane) {
	t.Helper()
	if !p.vp.Following() || p.vp.Unseen() != 0 {
		t.Fatalf("reopened thread has following %v unseen %d", p.vp.Following(), p.vp.Unseen())
	}
	if end := p.vp.Total() - 600; p.vp.Offset() != end {
		t.Fatalf("reopened thread shows offset %v, want its end at %v", p.vp.Offset(), end)
	}
	if _, ok := h.button("Jump to latest"); ok {
		t.Fatal("a reopened thread offers Jump to latest")
	}
	h.expect("reply 17")
}
