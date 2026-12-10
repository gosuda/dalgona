//go:build gui

package shell

import (
	"image"
	"testing"

	"gioui.org/io/event"
	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type cardCase struct {
	name  string
	open  func(t *testing.T) (*harness, *state.View)
	ring  func(s *Shell) []event.Tag
	start int
}

var cardCases = []cardCase{
	{
		name: "close",
		open: func(t *testing.T) (*harness, *state.View) {
			h := newHarness(t)
			snap := connectedView(manyRows(2)...)
			snap.Threads = []*state.ThreadView{openThread(state.ThreadKey{Endpoint: local, Thread: "thread-0"}, "Thread 0")}
			v := snap.View()
			h.settle(v)
			h.click(v, "Thread 0")
			if !h.shell.Closing(v, CloseScope{Terminals: []string{"Terminal t-1 in Thread 0"}}) {
				t.Fatal("close did not ask")
			}
			return h, v
		},
		ring:  func(s *Shell) []event.Tag { return []event.Tag{&s.closeAnyway, &s.keepOpen} },
		start: 1,
	},
	{
		name: "switch",
		open: func(t *testing.T) (*harness, *state.View) {
			h := newHarness(t)
			snap, _, _ := queuedSnapshot()
			v := snap.View()
			h.settle(v)
			h.click(v, "Thread 0")
			h.click(v, "Thread 1")
			return h, v
		},
		ring:  func(s *Shell) []event.Tag { return []event.Tag{&s.switching.discard, &s.switching.cancel} },
		start: 1,
	},
	{
		name: "status details",
		open: func(t *testing.T) (*harness, *state.View) {
			snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
			h, v := openBand(t, snap, image.Pt(1600, 800))
			h.click(v, "Approval ask")
			return h, v
		},
		ring:  func(s *Shell) []event.Tag { return []event.Tag{&s.panel.folder, &s.panel.done} },
		start: 1,
	},
}

func TestTabAndShiftTabStayInsideEachShellCard(t *testing.T) {
	for _, c := range cardCases {
		t.Run(c.name, func(t *testing.T) {
			h, v := c.open(t)
			h.settle(v)
			ring := c.ring(h.shell)
			at := c.start
			if !h.focused(ring[at]) {
				t.Fatalf("the card did not take focus at ring position %d", at)
			}
			for step, mods := range []key.Modifiers{0, 0, 0, key.ModShift, key.ModShift, key.ModShift, 0} {
				at = ringStep(at, len(ring), mods)
				h.tab(v, mods)
				h.frame(v)
				if !h.focused(ring[at]) {
					t.Fatalf("step %d (modifiers %v) left focus off ring position %d", step, mods, at)
				}
			}
		})
	}
}

func ringStep(at, size int, mods key.Modifiers) int {
	if mods == 0 {
		return (at + 1) % size
	}
	return (at + size - 1) % size
}

func openDetails(t *testing.T, item string) (*harness, state.Snapshot, *state.View) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1600, 800))
	h.click(v, item)
	h.settle(v)
	if !h.focused(&h.shell.panel.done) {
		t.Fatalf("the details card opened by %q did not take focus", item)
	}
	return h, snap, v
}

func TestClosingAPanelReturnsFocusToItsOpener(t *testing.T) {
	t.Run("band item", func(t *testing.T) {
		h, _, v := openDetails(t, "Approval ask")
		h.click(v, closeLabel)
		h.settle(v)
		if !h.focused(&h.shell.band.items[bandApproval]) {
			t.Error("closing the details card did not return focus to the approval item")
		}
	})
	t.Run("model button", func(t *testing.T) {
		snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
		h, v := openBand(t, snap, image.Pt(1600, 800))
		h.click(v, "gpt-test")
		h.click(v, "Close model")
		h.settle(v)
		if !h.focused(&h.shell.band.model) {
			t.Error("closing the model panel did not return focus to the model button")
		}
	})
	t.Run("thread menu", func(t *testing.T) {
		snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
		h, v := openBand(t, snap, image.Pt(1600, 800))
		h.click(v, menuLabel)
		h.settle(v)
		h.click(v, "Rename")
		h.click(v, "Close rename")
		h.settle(v)
		if !h.focused(&h.shell.menu.toggle) {
			t.Error("closing the rename panel did not return focus to the thread menu button")
		}
	})
}

func TestClosingAPanelWithoutItsOpenerFocusesTheComposerOrTheTranscript(t *testing.T) {
	for phase, want := range map[client.Phase]string{client.PhaseConnected: "composer", client.PhaseOffline: "transcript"} {
		h, snap, _ := openDetails(t, "2 follow-ups queued")
		snap.FollowUps = nil
		snap.Endpoints[0].Phase, snap.Endpoints[0].Live = phase, phase == client.PhaseConnected
		v := snap.View()
		h.settle(v)
		if _, ok := h.button("2 follow-ups queued"); ok {
			t.Fatal("the queue item stayed without queued follow-ups")
		}
		h.click(v, closeLabel)
		h.settle(v)
		target := map[string]event.Tag{"composer": h.composer.FocusTag(), "transcript": h.transcript.FocusTag()}[want]
		if !h.focused(target) {
			t.Errorf("with the opener gone and the endpoint in phase %v, focus did not move to the %s", phase, want)
		}
	}
}

func TestDismissingCommandPaletteAndCommandPanelRestoresComposerFocus(t *testing.T) {
	snap, key0 := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1600, 800))
	h.focus(v, h.composer.FocusTag())
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("composer did not acquire initial focus")
	}
	h.press(v, "K", key.ModShortcut)
	h.frame(v)
	if !h.shell.palette.open {
		t.Fatal("command palette did not open on Mod+K")
	}
	h.press(v, key.NameEscape, 0)
	if h.shell.palette.open {
		t.Fatal("Escape did not close the command palette")
	}
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("dismissing command palette did not restore composer focus on the dismissal frame")
	}
	h.shell.openPanel(Route{Panel: "model", Thread: key0}, nil)
	h.settle(v)
	h.click(v, "Close model")
	if !h.woke {
		t.Fatal("closing a modal panel opened from composer did not schedule deterministic focus restore frame")
	}
	h.frame(v)
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("dismissing a slash command panel did not restore composer focus")
	}
}

func TestRunningPaletteCommandDoesNotStealFocusBackToComposer(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1600, 800))
	h.focus(v, h.composer.FocusTag())
	h.press(v, "K", key.ModShortcut)
	h.frame(v)
	h.click(v, "Model")
	h.settle(v)
	if !h.shell.panel.showing("model") {
		t.Fatal("selecting Model from palette did not open the model panel")
	}
	if h.focused(h.composer.FocusTag()) {
		t.Fatal("opening Model from palette left stale restore state that stole focus back to composer")
	}
	h.click(v, "Close model")
	h.frame(v)
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("closing Model opened via palette did not restore composer focus")
	}
}
