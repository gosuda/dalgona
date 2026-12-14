//go:build gui

package chrome

import (
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	TooltipDelay         = 700 * time.Millisecond
	TooltipsKey          = "dalgona.tooltips"
	tooltipMaxWidth      = theme.Dp(320)
	tooltipAnchorSpacing = theme.Space1
)

type TooltipSpec struct {
	Shaper     *text.Shaper
	Palette    theme.Palette
	Text       string
	Hovered    bool
	Focused    bool
	Above      bool
	AlignRight bool
}

type Tooltip struct {
	visible   bool
	since     time.Time
	text      string
	dismissed bool
}

func (t *Tooltip) Visible() bool {
	return t.visible
}

func (t *Tooltip) Reset() {
	*t = Tooltip{}
}

func (t *Tooltip) update(gtx layout.Context, spec TooltipSpec) bool {
	tip := spec.Text
	if (!spec.Hovered && !spec.Focused) || tip == "" {
		t.Reset()
		return false
	}
	if t.text != tip {
		t.visible = false
		t.since = gtx.Now
		t.text = tip
		t.dismissed = false
	}
	if t.dismissed {
		return false
	}
	if !t.visible && !spec.Focused {
		due := t.since.Add(TooltipDelay)
		if gtx.Now.Before(due) {
			gtx.Execute(op.InvalidateCmd{At: due})
			return false
		}
	}
	t.visible = true
	return true
}

func (t *Tooltip) Dismiss() {
	t.dismissed = true
	t.visible = false
}

func (t *Tooltip) Paint(gtx layout.Context, spec TooltipSpec, anchor image.Point) {
	if !t.visible || t.text == "" || spec.Shaper == nil {
		return
	}
	padX, padY := Dp(gtx, theme.Space2), Dp(gtx, theme.Space1)
	maxW := Dp(gtx, tooltipMaxWidth)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW-2*padX), gtx.Constraints.Max.Y)}
	st := TextStyle{
		Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingBody, Tracking: theme.TrackingCaption, Color: spec.Palette.Text, MaxLines: 2,
	}
	call, textDims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, spec.Shaper, st, t.text)
	})
	size := textDims.Size.Add(image.Pt(2*padX, 2*padY))
	at := tooltipOffset(gtx, anchor, size, spec)
	macro := op.Record(gtx.Ops)
	off := op.Offset(at).Push(gtx.Ops)
	box := image.Rectangle{Max: size}
	radius := Dp(gtx, theme.RadiusEdit)
	FillRRect(gtx, spec.Palette.Surface, box, radius)
	StrokeRRect(gtx, spec.Palette.Strong, box, radius, Dp(gtx, theme.BorderWidth))
	Place(gtx, image.Pt(padX, padY), call)
	off.Pop()
	op.Defer(gtx.Ops, macro.Stop())
}

func (t *Tooltip) Layout(gtx layout.Context, spec TooltipSpec, w layout.Widget) layout.Dimensions {
	dims := w(gtx)
	if t.update(gtx, spec) {
		if tips, ok := gtx.Values[TooltipsKey].(*[]*Tooltip); ok {
			*tips = append(*tips, t)
		}
		t.Paint(gtx, spec, dims.Size)
	}
	return dims
}

func tooltipOffset(gtx layout.Context, anchor, size image.Point, spec TooltipSpec) image.Point {
	gap := Dp(gtx, tooltipAnchorSpacing)
	x := 0
	if spec.AlignRight {
		x = anchor.X - size.X
	}
	y := anchor.Y + gap
	if spec.Above {
		y = -size.Y - gap
	}
	return image.Pt(x, y)
}
