//go:build gui

package chrome

import (
	"image"
	"image/color"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	pointHoverAlpha   uint8 = 0x14
	inlineKeycapAlpha uint8 = 0x55
)

type ButtonKind uint8

const (
	ButtonQuiet ButtonKind = iota
	ButtonSecondary
	ButtonPoint
	ButtonDestructive
	ButtonDecision
)

type ButtonLook struct {
	Fill         color.NRGBA
	Edge         color.NRGBA
	Ink          color.NRGBA
	HoverOverlay color.NRGBA
	Inline       theme.Dp
}

func ResolveButtonLook(kind ButtonKind, disabled, hovered bool, p theme.Palette, hue theme.Hue) ButtonLook {
	if disabled {
		inline := theme.Space5
		if kind == ButtonDecision {
			inline = theme.DecisionPadding
		}
		return ButtonLook{Fill: p.Tone, Edge: p.Line, Ink: p.Dim, Inline: inline}
	}
	look := restButtonLook(kind, p, hue)
	if hovered {
		applyButtonHover(&look, kind, p, hue)
	}
	return look
}

func restButtonLook(kind ButtonKind, p theme.Palette, hue theme.Hue) ButtonLook {
	switch kind {
	case ButtonPoint:
		return ButtonLook{Fill: hue.Fill, Edge: hue.Fill, Ink: hue.Ink, Inline: theme.Space5}
	case ButtonSecondary:
		return ButtonLook{Fill: p.Tone, Edge: p.Strong, Ink: p.Text, Inline: theme.Space5}
	case ButtonDestructive:
		return ButtonLook{Edge: p.FailedText, Ink: p.FailedText, Inline: theme.Space5}
	case ButtonDecision:
		return ButtonLook{Edge: p.Strong, Ink: p.Text, Inline: theme.DecisionPadding}
	case ButtonQuiet:
	}
	return ButtonLook{Ink: p.Dim, Inline: theme.Space3}
}

func applyButtonHover(look *ButtonLook, kind ButtonKind, p theme.Palette, hue theme.Hue) {
	switch kind {
	case ButtonPoint:
		overlay := hue.Ink
		overlay.A = pointHoverAlpha
		look.HoverOverlay = overlay
	case ButtonSecondary:
		look.Edge = p.Text
	case ButtonDestructive:
		look.Fill = p.Tone
	case ButtonDecision:
		look.Fill, look.Edge = p.Tone, p.Text
	case ButtonQuiet:
		look.Fill, look.Ink = p.Tone, p.Text
	}
}

type ButtonBox struct {
	Click    *widget.Clickable
	Look     ButtonLook
	Palette  theme.Palette
	Size     image.Point
	Radius   int
	Disabled bool
	Still    bool
}

func PaintButtonBox(gtx layout.Context, box ButtonBox, content func(gtx layout.Context)) {
	scale := PressScale(gtx, box.Click, box.Disabled, box.Still)
	bounds := image.Rectangle{Max: box.Size}
	if !box.Disabled && box.Click != nil {
		Cursor(gtx, bounds, pointer.CursorPointer)
	}
	ScaleAround(gtx, box.Size, scale, func() {
		if box.Look.Fill.A > 0 {
			FillRRect(gtx, box.Look.Fill, bounds, box.Radius)
		}
		if box.Look.HoverOverlay.A > 0 {
			FillRRect(gtx, box.Look.HoverOverlay, bounds, box.Radius)
		}
		if box.Look.Edge.A > 0 {
			StrokeRRect(gtx, box.Look.Edge, bounds, box.Radius, Dp(gtx, theme.BorderWidth))
		}
		content(gtx)
	})
	if box.Click != nil && gtx.Focused(box.Click) {
		FocusRing(gtx, box.Palette.Text, box.Size, box.Radius)
	}
}

type TextButton struct {
	Click    *widget.Clickable
	Label    string
	Kind     ButtonKind
	Disabled bool
	Still    bool
	Palette  theme.Palette
	Hue      theme.Hue
	Size     theme.Sp
	Height   theme.Dp
	Radius   theme.Dp
	Inline   theme.Dp
	MinWidth int
}

func TextButtonFace(gtx layout.Context, shaper *text.Shaper, spec TextButton) layout.Dimensions {
	hovered := spec.Click != nil && !spec.Disabled && spec.Click.Hovered()
	look := ResolveButtonLook(spec.Kind, spec.Disabled, hovered, spec.Palette, spec.Hue)
	inlineDp := spec.Inline
	if inlineDp == 0 {
		inlineDp = look.Inline
	}
	sizeSp := spec.Size
	if sizeSp == 0 {
		sizeSp = theme.SizeLabel
	}
	heightDp := spec.Height
	if heightDp == 0 {
		heightDp = theme.ControlHeight
	}
	radiusDp := spec.Radius
	if radiusDp == 0 {
		radiusDp = theme.RadiusControl
	}
	pad := Dp(gtx, inlineDp)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*pad)
	st := TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: sizeSp,
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: look.Ink, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, spec.Label)
	})
	size := image.Pt(max(spec.MinWidth, dims.Size.X+2*pad), max(Dp(gtx, heightDp), dims.Size.Y))
	PaintButtonBox(gtx, ButtonBox{
		Click: spec.Click, Look: look, Palette: spec.Palette,
		Size: size, Radius: Dp(gtx, radiusDp), Disabled: spec.Disabled, Still: spec.Still,
	}, func(gtx layout.Context) {
		Place(gtx, image.Pt(pad, (size.Y-dims.Size.Y)/2), call)
	})
	return layout.Dimensions{Size: size}
}

func Keycap(gtx layout.Context, shaper *text.Shaper, p theme.Palette, label string) layout.Dimensions {
	padX, padY := Dp(gtx, theme.Space2), Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	st := TextStyle{
		Face: platform.CodeFace, Weight: theme.WeightTitle, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Text, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, label)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	bounds := image.Rectangle{Max: size}
	radius := Dp(gtx, theme.RadiusEdit)
	FillRRect(gtx, p.Tone, bounds, radius)
	StrokeRRect(gtx, p.Line, bounds, radius, Dp(gtx, theme.BorderWidth))
	Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size, Baseline: dims.Baseline + padY}
}

func InlineKeycap(gtx layout.Context, shaper *text.Shaper, ink color.NRGBA, label string) layout.Dimensions {
	padX, padY := Dp(gtx, theme.Space1), Dp(gtx, theme.BorderWidth)*2
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	st := TextStyle{
		Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: ink, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, label)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	edge := ink
	edge.A = inlineKeycapAlpha
	StrokeRRect(gtx, edge, image.Rectangle{Max: size}, Dp(gtx, theme.RadiusEdit), Dp(gtx, theme.BorderWidth))
	Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size, Baseline: dims.Baseline + padY}
}

func KeySequence(gtx layout.Context, shaper *text.Shaper, p theme.Palette, seq string) layout.Dimensions {
	parts := strings.Split(seq, ", ")
	if len(parts) == 1 {
		return Keycap(gtx, shaper, p, parts[0])
	}
	gap := Dp(gtx, theme.Space1)
	limit := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	type placedCap struct {
		call op.CallOp
		at   image.Point
	}
	placed := make([]placedCap, 0, len(parts))
	var x, y, line, width int
	for _, part := range parts {
		call, dims := Record(child, func(gtx layout.Context) layout.Dimensions {
			return Keycap(gtx, shaper, p, part)
		})
		if x > 0 && x+dims.Size.X > limit {
			x, y, line = 0, y+line+gap, 0
		}
		placed = append(placed, placedCap{call: call, at: image.Pt(x, y)})
		x += dims.Size.X + gap
		line = max(line, dims.Size.Y)
		width = max(width, x-gap)
	}
	for _, pc := range placed {
		Place(gtx, pc.at, pc.call)
	}
	return layout.Dimensions{Size: image.Pt(width, y+line)}
}
