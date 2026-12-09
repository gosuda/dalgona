//go:build gui

package transcript

import (
	"testing"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
)

func TestControlOOpensTheLatestFinishedRowWhileAnotherControlHasFocus(t *testing.T) {
	withTranscript(t, commandTurn, func(t *testing.T, h *harness) {
		focusStandInComposer(t, h)
		if h.tr.review.active() || h.has("Find in full text") {
			t.Fatal("the viewer is open before ModShortcut+O")
		}
		h.keyPress("O", 0)
		h.settle()
		if h.tr.review.active() {
			t.Fatal("unmodified O opened the full-text viewer")
		}
		h.keyPress("O", key.ModShortcut)
		h.settle()
		if !h.tr.review.active() {
			t.Fatalf("ModShortcut+O with another control focused opened no viewer among %q", h.labels())
		}
		h.expect("Find in full text")
	})
}

func focusStandInComposer(t *testing.T, h *harness) {
	t.Helper()
	composer := new(int)
	h.after = func(gtx layout.Context) {
		event.Op(gtx.Ops, composer)
		for {
			if _, ok := gtx.Event(key.FocusFilter{Target: composer}); !ok {
				return
			}
		}
	}
	h.frame()
	h.router.Source().Execute(key.FocusCmd{Tag: composer})
	h.frame()
	if !h.router.Source().Focused(composer) {
		t.Fatal("the stand-in composer did not take focus")
	}
}
