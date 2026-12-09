//go:build gui

package shell

import (
	"image/color"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestButtonVariantsUseTheirRegisteredColorRoles(t *testing.T) {
	p := theme.Night.Palette()
	none := color.NRGBA{}
	for _, c := range []struct {
		name            string
		button          button
		fill, edge, ink color.NRGBA
	}{
		{"secondary", button{variant: secondary}, p.Tone, p.Strong, p.Text},
		{"quiet", button{variant: quiet}, none, none, p.Dim},
		{"destructive", button{variant: destructive}, none, p.FailedText, p.FailedText},
		{"busy secondary", button{variant: secondary, busy: true}, p.Tone, p.Line, p.Dim},
		{"busy destructive", button{variant: destructive, busy: true}, p.Tone, p.Line, p.Dim},
		{"quiet with an unmet prerequisite", button{variant: quiet, reason: "Open a thread first"}, p.Tone, p.Line, p.Dim},
	} {
		look := c.button.look(p)
		if look.Fill != c.fill || look.Edge != c.edge || look.Ink != c.ink {
			t.Errorf("%s draws fill %v, edge %v, ink %v; want fill %v, edge %v, ink %v", c.name, look.Fill, look.Edge, look.Ink, c.fill, c.edge, c.ink)
		}
	}
}

func TestEveryModalCardPaintsItsPointedButtonInTheThreadHue(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.shell.switching.ask = &switchAsk{to: state.ThreadKey{Endpoint: local, Thread: "thread-1"}, count: 1}
	f := h.shell.prepare(Frame{Theme: theme.Night, View: v})
	hue := theme.Night.Point("thread-0")
	for name, spec := range map[string]cardSpec{"status": h.shell.statusSpec(f), "switch": h.shell.switchSpec(f), "close": h.shell.closeSpec(f)} {
		pointedCount := 0
		for _, b := range spec.buttons {
			if b.variant == pointed {
				pointedCount++
				checkPointedLook(t, name, b, f.palette, hue)
			}
		}
		if pointedCount != 1 {
			t.Errorf("%s card has %d pointed buttons, want exactly one point holder", name, pointedCount)
		}
	}
}

func checkPointedLook(t *testing.T, card string, b button, p theme.Palette, hue theme.Hue) {
	t.Helper()
	look := b.look(p)
	if look.Ink.A != 0xff || look.Fill.A != 0xff || look.Ink == look.Fill {
		t.Errorf("%s card: %q paints ink %v on fill %v, want opaque ink on an opaque fill", card, b.label, look.Ink, look.Fill)
	}
	if look.Fill != hue.Fill || look.Ink != hue.Ink {
		t.Errorf("%s card: %q paints ink %v on fill %v, want the hue of thread-0 (%v on %v)", card, b.label, look.Ink, look.Fill, hue.Ink, hue.Fill)
	}
}
