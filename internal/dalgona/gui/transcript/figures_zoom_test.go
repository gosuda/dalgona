//go:build gui

package transcript

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

const zoomFigureTurn = "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"40\"><rect width=\"400\" height=\"40\" fill=\"#204060\"/></svg>\n```"

func figureDeps(t *testing.T, write func([]byte) error) Deps {
	t.Helper()
	deps, _ := imageClipboardDeps(t, write)
	faces := mathDeps(t)
	deps.Math, deps.MathText, deps.FigureText = faces.Math, faces.MathText, faces.FigureText
	return deps
}

func awaitFigure(t *testing.T, h *harness) {
	t.Helper()
	h.size = image.Pt(800, 900)
	waitFor(t, "the rendered svg figure", func() bool {
		h.frame()
		return h.has("svg figure")
	})
}

func figureSize(t *testing.T, h *harness) image.Point {
	t.Helper()
	h.frame()
	for _, n := range h.nodes {
		if n.Desc.Label == "svg figure" {
			return n.Desc.Bounds.Size()
		}
	}
	t.Fatalf("no svg figure among %q", h.labels())
	return image.Point{}
}

func onlyFigure(t *testing.T, h *harness) *figureState {
	t.Helper()
	for _, s := range h.tr.figures {
		if s.canvas != nil {
			return s
		}
	}
	t.Fatal("no rendered figure state")
	return nil
}

func TestFigureZoomFitAndPanControls(t *testing.T) {
	withTranscriptLive(t, figureDeps(t, nil), assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		if got := figureSize(t, h); got != image.Pt(400, 40) {
			t.Fatalf("fitted figure = %v, want its natural 400 by 40", got)
		}
		if _, ok := h.button("Pan right"); ok {
			t.Fatal("a figure that fits its column offers a pan control")
		}
		h.click("Zoom in")
		visible := figureSize(t, h)
		if visible.Y != 80 || visible.X <= 400 || visible.X >= 800 {
			t.Fatalf("figure at the first zoom step = %v, want 80 high and clipped to the column", visible)
		}
		s := onlyFigure(t, h)
		checkFigurePan(t, h, s, 800-visible.X)
		h.click("Zoom out")
		if got := figureSize(t, h); got != image.Pt(400, 40) {
			t.Fatalf("figure after Zoom out = %v, want 400 by 40", got)
		}
		checkFigureZoomLimitAndFit(t, h, s)
	})
}

func checkFigureZoomLimitAndFit(t *testing.T, h *harness, s *figureState) {
	t.Helper()
	for range 4 {
		h.click("Zoom in")
	}
	if got := figureSize(t, h); got.Y != 320 {
		t.Fatalf("figure height after four Zoom in presses = %d, want 320: zoom stops at eight times the fit", got.Y)
	}
	h.click("Fit")
	if got := figureSize(t, h); got != image.Pt(400, 40) || s.zoom.pan != 0 {
		t.Fatalf("figure after Fit = %v with pan %d, want 400 by 40 with no pan", got, s.zoom.pan)
	}
}

func checkFigurePan(t *testing.T, h *harness, s *figureState, end int) {
	t.Helper()
	h.click("Pan right")
	if s.zoom.pan != end {
		t.Fatalf("pan after Pan right = %d, want %d: the 800 pixel figure ends at the column edge", s.zoom.pan, end)
	}
	h.click("Pan left")
	if s.zoom.pan != 0 {
		t.Fatalf("pan after Pan left = %d, want 0", s.zoom.pan)
	}
}

func TestFigureCopyImagePublishesTheRasterizedDisplayList(t *testing.T) {
	var copied []byte
	deps := figureDeps(t, func(data []byte) error {
		copied = bytes.Clone(data)
		return nil
	})
	withTranscriptLive(t, deps, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		h.click("Copy image")
		waitFor(t, "the figure clipboard image", func() bool {
			h.frame()
			return len(copied) > 0 || strings.HasPrefix(h.tr.notice, "Copy image failed:")
		})
		if h.tr.notice != "Copied the figure image." {
			t.Fatalf("copy notice = %q", h.tr.notice)
		}
		got, err := png.Decode(bytes.NewReader(copied))
		if err != nil {
			t.Fatalf("clipboard did not receive PNG: %v", err)
		}
		if got.Bounds() != image.Rect(0, 0, 400, 40) {
			t.Fatalf("clipboard figure bounds = %v, want 400 by 40", got.Bounds())
		}
		if c := color.NRGBAModel.Convert(got.At(200, 20)); c != (color.NRGBA{R: 0x20, G: 0x40, B: 0x60, A: 0xff}) {
			t.Fatalf("clipboard figure pixel = %v, want the #204060 fill", c)
		}
	})
}
