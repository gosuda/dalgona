//go:build gui

package chrome

import (
	"image"
	"image/color"
	"math"

	"gioui.org/layout"
	"gioui.org/op/clip"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	darkHairlineAlpha  uint8 = 0x16
	lightHairlineAlpha uint8 = 0x80
)

type BarEdge uint8

const (
	BarNone BarEdge = iota
	BarTop
	BarBottom
)

type BarStyle struct {
	Theme  theme.Name
	Opaque bool
	Edge   BarEdge
}

func IsHighContrast(name theme.Name) bool {
	return name == name.WithHighContrast()
}

func OpaqueChrome(name theme.Name, reducedTransparency bool) bool {
	return reducedTransparency || IsHighContrast(name)
}

func alphaByte(ratio float32) uint8 {
	clamped := min(max(float64(ratio), 0), 1)
	return uint8(math.Round(clamped * 255))
}

func FrostedFill(name theme.Name, opaque bool) color.NRGBA {
	c := name.Palette().Surface
	if !OpaqueChrome(name, opaque) {
		c.A = alphaByte(theme.ChromeOpacity)
	}
	return c
}

func FrostedBlur(name theme.Name, opaque bool) theme.Dp {
	if OpaqueChrome(name, opaque) {
		return 0
	}
	return theme.ChromeBlur
}

func ScrimFill(name theme.Name, opaque bool) color.NRGBA {
	c := name.Palette().Canvas
	if !OpaqueChrome(name, opaque) {
		c.A = alphaByte(theme.ScrimOpacity)
	}
	return c
}

func Scrim(gtx layout.Context, name theme.Name, opaque bool, bounds image.Rectangle) {
	FillRect(gtx, ScrimFill(name, opaque), bounds)
}

func topHighlight(name theme.Name, p theme.Palette) color.NRGBA {
	if IsHighContrast(name) {
		return color.NRGBA{}
	}
	if p.Text.R > p.Surface.R {
		c := p.Text
		c.A = darkHairlineAlpha
		return c
	}
	if p.Canvas.R > p.Surface.R {
		c := p.Canvas
		c.A = lightHairlineAlpha
		return c
	}
	return color.NRGBA{}
}

func PaintCard(gtx layout.Context, name theme.Name, bounds image.Rectangle, radius int) {
	p := name.Palette()
	border := Dp(gtx, theme.BorderWidth)
	FillRRect(gtx, p.Surface, bounds, radius)
	paintCardSheen(gtx, topHighlight(name, p), bounds, radius, border)
	StrokeRRect(gtx, p.Line, bounds, radius, border)
}

func paintCardSheen(gtx layout.Context, sheen color.NRGBA, bounds image.Rectangle, radius, border int) {
	if sheen.A == 0 || bounds.Dy() <= 2*border || bounds.Dx() <= 2*border {
		return
	}
	defer clip.UniformRRect(bounds, radius).Push(gtx.Ops).Pop()
	FillRect(gtx, sheen, image.Rect(bounds.Min.X+border, bounds.Min.Y+border, bounds.Max.X-border, bounds.Min.Y+2*border))
}

func Card(gtx layout.Context, name theme.Name, radius theme.Dp, w layout.Widget) layout.Dimensions {
	call, dims := Record(gtx, w)
	bounds := image.Rectangle{Max: dims.Size}
	r := Dp(gtx, radius)
	p := name.Palette()
	border := Dp(gtx, theme.BorderWidth)
	FillRRect(gtx, p.Surface, bounds, r)
	paintCardSheen(gtx, topHighlight(name, p), bounds, r, border)
	func() {
		defer clip.UniformRRect(bounds, r).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
	}()
	StrokeRRect(gtx, p.Line, bounds, r, border)
	return dims
}

func barSheenY(edge BarEdge, border int) int {
	if edge == BarTop {
		return border
	}
	return 0
}

func paintBarSheen(gtx layout.Context, st BarStyle, size image.Point, border int) {
	if OpaqueChrome(st.Theme, st.Opaque) {
		return
	}
	sheen := topHighlight(st.Theme, st.Theme.Palette())
	y := barSheenY(st.Edge, border)
	if sheen.A > 0 && size.Y > y {
		Rule(gtx, sheen, size.X, y)
	}
}

func FrostedBar(gtx layout.Context, st BarStyle, w layout.Widget) layout.Dimensions {
	call, dims := Record(gtx, w)
	p := st.Theme.Palette()
	bounds := image.Rectangle{Max: dims.Size}
	border := Dp(gtx, theme.BorderWidth)
	FillRect(gtx, FrostedFill(st.Theme, st.Opaque), bounds)
	paintBarSheen(gtx, st, dims.Size, border)
	call.Add(gtx.Ops)
	switch st.Edge {
	case BarTop:
		Rule(gtx, p.Line, dims.Size.X, 0)
	case BarBottom:
		Rule(gtx, p.Line, dims.Size.X, max(0, dims.Size.Y-border))
	case BarNone:
	}
	return dims
}

func RowHover(gtx layout.Context, p theme.Palette, bounds image.Rectangle, radius int, onTone bool) {
	fill := p.Tone
	if onTone {
		fill = p.Surface
	}
	if radius > 0 {
		FillRRect(gtx, fill, bounds, radius)
		return
	}
	FillRect(gtx, fill, bounds)
}
