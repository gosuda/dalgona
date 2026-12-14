//go:build gui

package transcript

import (
	"image"
	"image/color"
	"runtime"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestTranscriptFocusRing(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Setenv("EGL_PLATFORM", "surfaceless")
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
	withTranscriptLive(t, Deps{}, commandTurn, func(t *testing.T, h *harness) {
		w, err := headless.NewWindow(h.size.X, h.size.Y)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Release()
		h.after = func(gtx layout.Context) {
			if err := w.Frame(gtx.Ops); err != nil {
				t.Fatal(err)
			}
		}
		capture := func() *image.RGBA {
			h.frame()
			img := image.NewRGBA(image.Rectangle{Max: h.size})
			if err := w.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			return img
		}
		before := capture()
		tag := h.tr.FocusTag()
		h.router.Source().Execute(key.FocusCmd{Tag: tag})
		h.frame()
		after := capture()
		if !h.router.Source().Focused(tag) {
			t.Fatal("the transcript did not receive keyboard focus")
		}
		checkTranscriptRing(t, before, after, h.theme.Palette().Text)
	})
}

func checkTranscriptRing(t *testing.T, before, after *image.RGBA, text color.NRGBA) {
	t.Helper()
	size := after.Bounds().Size()
	for d := int(theme.FocusOffset); d < int(theme.FocusOffset+theme.FocusWidth); d++ {
		for _, pt := range []image.Point{
			{X: size.X / 2, Y: d},
			{X: size.X / 2, Y: size.Y - d - 1},
			{X: d, Y: size.Y / 2},
			{X: size.X - d - 1, Y: size.Y / 2},
		} {
			old, got := before.RGBAAt(pt.X, pt.Y), after.RGBAAt(pt.X, pt.Y)
			if old == got || got != color.RGBA(text) {
				t.Errorf("at %v: unfocused %v, focused %v, want a new %v ring", pt, old, got, text)
			}
		}
	}
}
