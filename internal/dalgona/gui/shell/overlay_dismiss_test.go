//go:build gui

package shell

import (
	"image"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDismissedOverlayLeavesNoPaintOrInput(t *testing.T) {
	for _, name := range []string{statusRoute, sandboxRoute, "palette"} {
		t.Run(name, func(t *testing.T) {
			checkOverlayDismissal(t, name)
		})
	}
}

func checkOverlayDismissal(t *testing.T, name string) {
	t.Helper()
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	if name == "palette" {
		h.shell.OpenPalette("")
	} else {
		h.shell.OpenPanel(Route{Panel: name})
	}
	h.settle(v)
	if !h.woke {
		t.Fatal("opening overlay did not animate")
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.settle(v)
	h.press(v, key.NameEscape, 0)
	if h.shell.modal() {
		t.Fatal("dismissed overlay retained modal input")
	}
	pixels := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.overlay(gtx, h.shell.prepare(Frame{Theme: h.theme, View: v}))
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	for _, channel := range pixels.Pix {
		if channel != 0 {
			t.Fatal("dismissed overlay still painted after Escape")
		}
	}
	h.click(v, "Approval ask")
	if !h.shell.panel.showing(statusRoute) {
		t.Fatal("dismissed overlay intercepted the band click")
	}
}
