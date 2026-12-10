//go:build gui

package figure

import (
	"image"
	"os"
	"runtime"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestCanvasCachesCallOpAcrossUnchangedFrames(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 80 40" width="80" height="40"><rect x="4" y="4" width="72" height="32" fill="#DA702C"/><circle cx="40" cy="20" r="10" fill="#9D4310"/></svg>`
	list, err := DecodeSVG([]byte(src), DecodeOptions{Profile: ProfileSVG})
	if err != nil {
		t.Fatal(err)
	}
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	canvas := NewCanvas(list, shaper, Faces{Sans: platform.ProseFace, Mono: platform.FigureCodeFace})
	firstOps, firstDims := layoutCachedFrame(canvas, 1)
	assertCacheState(t, canvas, 1, firstDims.Size, image.Pt(80, 40))
	var cachedOps *op.Ops
	for range 5 {
		ops, dims := layoutCachedFrame(canvas, 1)
		cachedOps = ops
		assertCacheState(t, canvas, 1, dims.Size, firstDims.Size)
	}
	canvas.Zoom = 2
	_, zoomedDims := layoutCachedFrame(canvas, 1)
	assertCacheState(t, canvas, 2, zoomedDims.Size, image.Pt(160, 80))
	_, scaledDims := layoutCachedFrame(canvas, 2)
	assertCacheState(t, canvas, 3, scaledDims.Size, image.Pt(320, 160))
	verifyCachedPixelsMatch(t, firstOps, cachedOps, image.Pt(80, 40))
}

func layoutCachedFrame(canvas *Canvas, pxPerDp float32) (*op.Ops, layout.Dimensions) {
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Metric:      unit.Metric{PxPerDp: pxPerDp, PxPerSp: pxPerDp},
		Constraints: layout.Exact(image.Pt(160, 80)),
	}
	return ops, canvas.Layout(gtx)
}

func assertCacheState(t *testing.T, canvas *Canvas, wantBuilds int, gotSize, wantSize image.Point) {
	t.Helper()
	if canvas.cacheBuilds != wantBuilds || gotSize != wantSize {
		t.Fatalf("cacheBuilds=%d size=%v, want %d and %v", canvas.cacheBuilds, gotSize, wantBuilds, wantSize)
	}
}

func verifyCachedPixelsMatch(t *testing.T, firstOps, cachedOps *op.Ops, size image.Point) {
	t.Helper()
	configureHeadlessEnv(t)
	a := renderFigureHeadless(t, size, firstOps)
	b := renderFigureHeadless(t, size, cachedOps)
	assertPixelsEqualAndNonBlank(t, a.Pix, b.Pix)
}

func configureHeadlessEnv(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return
	}
	if os.Getenv("EGL_PLATFORM") == "" {
		t.Setenv("EGL_PLATFORM", "surfaceless")
	}
	if os.Getenv("LIBGL_ALWAYS_SOFTWARE") == "" {
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
}

func assertPixelsEqualAndNonBlank(t *testing.T, a, b []byte) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("pixel lengths differ: %d vs %d", len(a), len(b))
	}
	nonZero := 0
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("cached frame byte %d = %d, want %d", i, b[i], a[i])
		}
		if a[i] != 0 {
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Fatal("rendered figure is blank")
	}
}

func renderFigureHeadless(t *testing.T, size image.Point, ops *op.Ops) *image.RGBA {
	t.Helper()
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatalf("headless.NewWindow: %v", err)
	}
	defer w.Release()
	if err := w.Frame(ops); err != nil {
		t.Fatalf("headless.Frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless.Screenshot: %v", err)
	}
	return img
}
