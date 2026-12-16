//go:build gui

package chrome

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestViewportWidthRowShowsAllFocusEdges(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	size := image.Pt(180, 48)
	p := theme.Day.Palette()
	var click widget.Clickable
	for range 2 {
		gtx := layout.Context{Ops: new(op.Ops), Source: r.router.Source(), Now: r.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Min: image.Pt(size.X, 0), Max: size}}
		gtx.Execute(key.FocusCmd{Tag: &click})
		viewport := clip.Rect{Max: size}.Push(gtx.Ops)
		FillRect(gtx, p.Surface, image.Rectangle{Max: size})
		Clickable(gtx, &click, p.Text, int(theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
			FillRect(gtx, p.Strong, image.Rect(0, size.Y/2-2, 4, size.Y/2+2))
			return layout.Dimensions{Size: gtx.Constraints.Max}
		})
		viewport.Pop()
		r.router.Frame(gtx.Ops)
		if !gtx.Focused(&click) {
			continue
		}
		img := renderHeadless(t, size, gtx.Ops)
		if got := img.RGBAAt(int(theme.FocusWidth+2*theme.FocusOffset)+1, size.Y/2); got.R != p.Strong.R {
			t.Errorf("focus obscured row marker: %v", got)
		}
		d := int(theme.FocusOffset)
		for _, pt := range []image.Point{{d, size.Y / 2}, {size.X - int(theme.ScrollTrackWidth) - d - 1, size.Y / 2}, {size.X / 2, d}, {size.X / 2, size.Y - d - 1}} {
			if got := img.RGBAAt(pt.X, pt.Y); contrastRatio(color.NRGBA(got), p.Surface) < 3 {
				t.Errorf("focus missing at %v: got %v", pt, got)
			}
		}
		return
	}
	t.Fatal("row did not gain focus")
}
