//go:build gui

package composer

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestRoundedBorderPixels(t *testing.T) {
	t.Setenv("EGL_PLATFORM", "surfaceless")
	for _, name := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		for _, scale := range []int{1, 2} {
			checkBorderPixels(t, name, scale)
		}
	}
}

func checkBorderPixels(t *testing.T, name theme.Name, scale int) {
	t.Helper()
	h := idleHarness(t, Host{})
	h.env.Theme = name
	p := name.Palette()
	size := image.Pt(900, 240).Mul(scale)
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Now:         h.now,
		Source:      h.router.Source(),
		Metric:      unit.Metric{PxPerDp: float32(scale), PxPerSp: float32(scale)},
		Constraints: layout.Constraints{Max: image.Pt(880, 180).Mul(scale)},
	}
	chrome.FillRect(gtx, p.Canvas, image.Rectangle{Max: size})
	origin := op.Offset(image.Pt(10, 10).Mul(scale)).Push(gtx.Ops)
	look := dockLook{theme: name, shaper: h.env.Shaper, palette: p, point: name.Point(h.env.Thread.Thread)}
	field := h.dock.composerCard(gtx, h.env, look)
	box := image.Pt(90, 40).Mul(scale)
	button := op.Offset(image.Pt(0, 180).Mul(scale)).Push(gtx.Ops)
	chrome.PaintButtonBox(gtx, chrome.ButtonBox{Size: box, Radius: 8 * scale, Look: chrome.ButtonLook{Fill: p.Surface, Edge: p.Strong}}, func(layout.Context) {})
	button.Pop()
	chrome.PaintCard(gtx, name, image.Rectangle{Max: box}.Add(image.Pt(120, 180).Mul(scale)), 12*scale)
	origin.Pop()
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	check := func(label string, x, y int, want color.NRGBA) {
		for dx := range scale {
			got := img.RGBAAt(x+dx, y)
			if !borderColorMatches(got, want) {
				t.Errorf("theme %d %dx %s pixel %d,%d: %v want %v, outside %v, inside %v", name, scale, label, x+dx, y, got, want, img.RGBAAt(x-1, y), img.RGBAAt(x+scale, y))
			}
		}
	}
	check("field", 10*scale, 10*scale+field.Size.Y/2, p.Strong)
	check("button", 10*scale, 210*scale, p.Strong)
	check("card", 130*scale, 210*scale, p.Line)
}

func borderColorMatches(got color.RGBA, want color.NRGBA) bool {
	dr := int(got.R) - int(want.R)
	dg := int(got.G) - int(want.G)
	db := int(got.B) - int(want.B)
	return got.A == want.A && min(dr, dg, db) >= -2 && max(dr, dg, db) <= 2
}
