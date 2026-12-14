//go:build gui

package transcript

import (
	"bytes"
	"image"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestKoreanTranscriptFrame(t *testing.T) {
	t.Setenv("EGL_PLATFORM", "surfaceless")
	faces, err := platform.FontCollection()
	if err != nil {
		t.Fatal(err)
	}
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
	plain := koreanPixels(t, shaper, "한국어")
	if bytes.Equal(plain, koreanPixels(t, shaper, "중국어")) {
		t.Error("different Korean syllables painted the same glyphs")
	}
	if bytes.Equal(plain, koreanPixels(t, shaper, "*한국어*")) {
		t.Error("Korean emphasis painted as plain text")
	}
}

func koreanPixels(t *testing.T, shaper *text.Shaper, source string) []byte {
	t.Helper()
	var pixels []byte
	withTranscriptLive(t, Deps{}, assistantTurn(source), func(t *testing.T, h *harness) {
		h.shaper = shaper
		h.tr = New(Deps{})
		h.settle()
		w, err := headless.NewWindow(h.size.X, h.size.Y)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Release()
		img := koreanFrame(t, h, w)
		pl := h.placedText("어")
		for y := pl.text.Y; y < pl.text.Y+pl.height; y++ {
			start := img.PixOffset(pl.text.X, y)
			pixels = append(pixels, img.Pix[start:start+64*4]...)
		}
	})
	return pixels
}

func koreanFrame(t *testing.T, h *harness, w *headless.Window) *image.RGBA {
	t.Helper()
	h.after = func(gtx layout.Context) {
		if err := w.Frame(gtx.Ops); err != nil {
			t.Fatal(err)
		}
	}
	h.frame()
	img := image.NewRGBA(image.Rectangle{Max: h.size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return img
}
