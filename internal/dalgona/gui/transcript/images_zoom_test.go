//go:build gui

package transcript

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

func wideImage(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3000, 200))
	for x := range 3000 {
		for y := range 200 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x / 12), G: uint8(y), B: 40, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func awaitFullSide(t *testing.T, h *harness, img *userImage, side int) {
	t.Helper()
	waitFor(t, "the full-size preview", func() bool {
		h.frame()
		return img.fullPicture != nil && (side == 0 || img.fullPreview.Side == side)
	})
}

func TestFullSizeImageZoomReplacesPreviewTilesAndPans(t *testing.T) {
	deps, woke := imageClipboardDeps(t, func([]byte) error { return nil })
	pixels := deps.Figures.Supervisor.Pixels()
	withTranscriptLive(t, deps, storedImageTurn("map.png", "image/png", wideImage(t)), func(t *testing.T, h *harness) {
		waitForImageRenderer(t, woke)
		h.frame()
		img := h.tr.panes[h.key].rows[identity(h.key, "u1", "i1")].images[0]
		h.click("View full size for map.png")
		awaitFullSide(t, h, img, 0)
		column := img.fullPreview.Side
		if got := img.fullPicture.Size().X; got != column || column >= 800 {
			t.Fatalf("fitted preview is %d wide for side %d, want the column width", got, column)
		}
		h.click("Zoom in image 1")
		awaitFullSide(t, h, img, 2*column)
		first := img.fullPreview
		h.click("Zoom in image 1")
		if pixels.HasPreview(first) {
			t.Fatal("the obsolete preview tiles stayed in the pixel cache while their replacement was requested")
		}
		awaitFullSide(t, h, img, 2048)
		checkTopZoomPanAndFit(t, h, img, pixels, column)
	})
}

func checkTopZoomPanAndFit(t *testing.T, h *harness, img *userImage, pixels *figure.PixelCache, column int) {
	t.Helper()
	top := img.fullPreview
	if got, source := img.fullPicture.Size(), img.fullPicture.SourceSize(); got.X != 2048 || source != image.Pt(3000, 200) {
		t.Fatalf("top zoom preview = %v of source %v, want 2048 wide of 3000 by 200", got, source)
	}
	h.click("Zoom in image 1")
	h.frame()
	if img.fullPreview != top || img.fullPicture == nil {
		t.Fatalf("Zoom in past the tile bound requested side %d", img.fullPreview.Side)
	}
	h.click("Pan right image 1")
	if want := column * 3 / 4; img.zoom.pan != want {
		t.Fatalf("pan after Pan right = %d, want %d: three quarters of the column", img.zoom.pan, want)
	}
	h.click("Fit image 1")
	awaitFullSide(t, h, img, column)
	if img.zoom.pan != 0 || pixels.HasPreview(top) {
		t.Fatalf("Fit left pan %d and top zoom tiles cached = %v", img.zoom.pan, pixels.HasPreview(top))
	}
	if _, ok := pixels.Preview(figure.PreviewKey{Image: top.Image, Side: column}); !ok {
		t.Fatal("the fitted preview is not in the shared pixel cache")
	}
}
