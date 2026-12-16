//go:build gui

package shell

import (
	"image"
	"image/color"
	"math"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func sidebarPixels(t *testing.T, h *harness, draw layout.Widget) *image.RGBA {
	t.Helper()
	t.Setenv("EGL_PLATFORM", "surfaceless")
	size := image.Pt(900, 200)
	gtx := layout.Context{Ops: new(op.Ops), Now: h.now, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: layout.Exact(size)}
	dims := draw(gtx)
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return img.SubImage(image.Rectangle{Max: dims.Size}).(*image.RGBA)
}

func edgeLuminance(c color.RGBA) float64 {
	linear := func(channel uint8) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

func TestFilterAndKeycapRestEdgesMeetContrast(t *testing.T) {
	h := newHarness(t)
	for _, name := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		p := name.Palette()
		for label, draw := range map[string]layout.Widget{
			"filter": func(gtx layout.Context) layout.Dimensions { return h.shell.filterField(gtx, p) },
			"keycap": func(gtx layout.Context) layout.Dimensions { return chrome.Keycap(gtx, h.shell.shaper, p, "Esc") },
		} {
			img := sidebarPixels(t, h, draw)
			x := img.Bounds().Dx() / 2
			a, b := edgeLuminance(img.RGBAAt(x, 0)), edgeLuminance(img.RGBAAt(x, 3))
			if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 3 {
				t.Errorf("theme %d %s edge contrast %.2f below 3:1", name, label, ratio)
			}
		}
	}
}

func TestDrawerScrimTracksSlideProgress(t *testing.T) {
	h := newHarness(t)
	h.shell.sidebar.drawerOpen = true
	f := h.shell.prepare(Frame{Theme: theme.Night, View: state.Snapshot{}.View()})
	for _, progress := range []float32{0, 0.25, 0.5, 1} {
		h.shell.sidebar.drawerSlide.Jump(progress)
		img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
			h.shell.layoutNarrowDrawer(gtx, f)
			return layout.Dimensions{Size: gtx.Constraints.Max}
		})
		got := img.RGBAAt(img.Bounds().Max.X-1, 10).A
		want := float64(theme.ScrimOpacity) * 255 * float64(progress)
		if math.Abs(float64(got)-want) > 1 {
			t.Errorf("progress %.2f scrim alpha %d, want %.0f", progress, got, want)
		}
	}
}
