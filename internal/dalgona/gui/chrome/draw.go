//go:build gui

package chrome

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func Cursor(gtx layout.Context, bounds image.Rectangle, c pointer.Cursor) {
	if bounds.Empty() {
		return
	}
	defer clip.Rect(bounds).Push(gtx.Ops).Pop()
	c.Add(gtx.Ops)
}

func Dp(gtx layout.Context, v theme.Dp) int {
	return gtx.Dp(unit.Dp(v))
}

func Material(gtx layout.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}

func Record(gtx layout.Context, w layout.Widget) (op.CallOp, layout.Dimensions) {
	m := op.Record(gtx.Ops)
	dims := w(gtx)
	return m.Stop(), dims
}

func Place(gtx layout.Context, at image.Point, call op.CallOp) {
	defer op.Offset(at).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

func FillRect(gtx layout.Context, c color.NRGBA, r image.Rectangle) {
	paint.FillShape(gtx.Ops, c, clip.Rect(r).Op())
}

func FillRRect(gtx layout.Context, c color.NRGBA, r image.Rectangle, radius int) {
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(r, radius).Op(gtx.Ops))
}

func StrokeRRect(gtx layout.Context, c color.NRGBA, r image.Rectangle, radius, width int) {
	if width <= 0 || r.Empty() {
		return
	}
	if 2*width >= min(r.Dx(), r.Dy()) {
		FillRRect(gtx, c, r, radius)
		return
	}
	half := float32(width) / 2
	defer op.Affine(f32.Affine2D{}.Offset(f32.Pt(half, half))).Push(gtx.Ops).Pop()
	r.Max = r.Max.Sub(image.Pt(width, width))
	radius = InnerRadius(radius, width/2)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: clip.UniformRRect(r, radius).Path(gtx.Ops), Width: float32(width)}.Op())
}

func Rule(gtx layout.Context, c color.NRGBA, width, y int) {
	FillRect(gtx, c, image.Rect(0, y, width, y+Dp(gtx, theme.BorderWidth)))
}

func InnerRadius(outer, inset int) int {
	if inset < 0 {
		inset = 0
	}
	return max(0, outer-inset)
}

func InnerRadiusDp(outer, inset theme.Dp) theme.Dp {
	if inset < 0 {
		inset = 0
	}
	return max(0, outer-inset)
}

func OuterRadius(inner, outset int) int {
	if inner <= 0 {
		return 0
	}
	if outset < 0 {
		outset = 0
	}
	return inner + outset
}

func FocusRing(gtx layout.Context, c color.NRGBA, size image.Point, radius int) {
	offset := Dp(gtx, theme.FocusOffset)
	width := Dp(gtx, theme.FocusWidth)
	grow := offset + width
	r := image.Rectangle{Min: image.Pt(-grow, -grow), Max: size.Add(image.Pt(grow, grow))}
	StrokeRRect(gtx, c, r, OuterRadius(radius, grow), width)
}

func Clickable(gtx layout.Context, click *widget.Clickable, ring color.NRGBA, radius int, w layout.Widget) layout.Dimensions {
	if gtx.Constraints.Min.X == gtx.Constraints.Max.X && gtx.Constraints.Min.Y == 0 {
		gutter := unit.Dp(theme.FocusWidth + 2*theme.FocusOffset)
		padding := layout.Inset{Left: gutter, Right: gutter + unit.Dp(theme.ScrollTrackWidth)}
		dims := click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return padding.Layout(gtx, w)
		})
		if gtx.Focused(click) {
			width := Dp(gtx, theme.FocusWidth)
			inset := Dp(gtx, theme.FocusOffset)
			bounds := image.Rectangle{Max: dims.Size.Sub(image.Pt(Dp(gtx, theme.ScrollTrackWidth), 0))}.Inset(inset)
			StrokeRRect(gtx, ring, bounds, InnerRadius(radius, inset), width)
		}
		return dims
	}
	dims := click.Layout(gtx, w)
	if gtx.Focused(click) {
		FocusRing(gtx, ring, dims.Size, radius)
	}
	return dims
}
