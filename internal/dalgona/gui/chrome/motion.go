//go:build gui

package chrome

import (
	"image"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Curve struct {
	X1, Y1, X2, Y2 float32
}

var (
	EaseOutCurve   = Curve{X1: theme.EaseOutCurveX1, Y1: theme.EaseOutCurveY1, X2: theme.EaseOutCurveX2, Y2: theme.EaseOutCurveY2}
	EaseInOutCurve = Curve{X1: theme.EaseInOutCurveX1, Y1: theme.EaseInOutCurveY1, X2: theme.EaseInOutCurveX2, Y2: theme.EaseInOutCurveY2}
)

func (c Curve) Eval(x float32) float32 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	target := float64(x)
	for range 24 {
		mid := (lo + hi) / 2
		if bezierAxis(mid, float64(c.X1), float64(c.X2)) < target {
			lo = mid
		} else {
			hi = mid
		}
	}
	return float32(bezierAxis((lo+hi)/2, float64(c.Y1), float64(c.Y2)))
}

func bezierAxis(t, p1, p2 float64) float64 {
	u := 1 - t
	return 3*u*u*t*p1 + 3*u*t*t*p2 + t*t*t
}

func EaseOut(x float32) float32 {
	return EaseOutCurve.Eval(x)
}

func EaseInOut(x float32) float32 {
	return EaseInOutCurve.Eval(x)
}

func PressScale(gtx layout.Context, click *widget.Clickable, disabled, still bool) float32 {
	if click == nil || disabled || still {
		return 1
	}
	h := click.History()
	if len(h) == 0 {
		return 1
	}
	p := h[len(h)-1]
	if p.End.IsZero() {
		return pressDownScale(gtx, p.Start)
	}
	return pressReleaseScale(gtx, p.Start, p.End)
}

func pressDownScale(gtx layout.Context, start time.Time) float32 {
	elapsed := max(0, gtx.Now.Sub(start))
	if elapsed >= theme.MotionQuick {
		return theme.PressScale
	}
	gtx.Execute(op.InvalidateCmd{})
	u := float32(elapsed) / float32(theme.MotionQuick)
	return 1 - (1-theme.PressScale)*EaseOut(u)
}

func pressReleaseScale(gtx layout.Context, start, end time.Time) float32 {
	held := end.Sub(start)
	if held <= 0 {
		return 1
	}
	elapsed := max(0, gtx.Now.Sub(end))
	if elapsed >= theme.MotionQuick {
		return 1
	}
	down := float32(1)
	if held < theme.MotionQuick {
		down = EaseOut(float32(held) / float32(theme.MotionQuick))
	}
	from := 1 - (1-theme.PressScale)*down
	gtx.Execute(op.InvalidateCmd{})
	u := float32(elapsed) / float32(theme.MotionQuick)
	return from + (1-from)*EaseOut(u)
}

func ScaleAround(gtx layout.Context, size image.Point, scale float32, draw func()) {
	if scale == 1 {
		draw()
		return
	}
	center := f32.Pt(float32(size.X)/2, float32(size.Y)/2)
	defer op.Affine(f32.AffineId().Scale(center, f32.Pt(scale, scale))).Push(gtx.Ops).Pop()
	draw()
}
