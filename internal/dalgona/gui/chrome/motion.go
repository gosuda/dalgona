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

var EaseOutCurve = Curve{X1: theme.EaseOutCurveX1, Y1: theme.EaseOutCurveY1, X2: theme.EaseOutCurveX2, Y2: theme.EaseOutCurveY2}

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

type EnterMotion struct {
	progress Transition
}

func (m *EnterMotion) Trigger() {
	if m.progress.target != 0 || !m.progress.initialized {
		m.progress.Jump(0)
	}
	m.progress.Set(1, false)
}

func (m *EnterMotion) Exit(gtx layout.Context, still bool) float32 {
	if !m.progress.initialized {
		return 0
	}
	m.progress.Set(0, still)
	return m.progress.Value(gtx, still)
}

func (m *EnterMotion) Opacity(gtx layout.Context, still bool) float32 {
	if !m.progress.initialized {
		return 1
	}
	return m.progress.Value(gtx, still)
}

func (m *EnterMotion) Scale(gtx layout.Context, still bool) float32 {
	return theme.EnterScale + (1-theme.EnterScale)*m.Opacity(gtx, still)
}

type Transition struct {
	initialized bool
	from        float32
	target      float32
	current     float32
	start       time.Time
	duration    time.Duration
	pending     bool
	active      bool
}

func (t *Transition) Jump(value float32) {
	t.initialized = true
	t.from = value
	t.target = value
	t.current = value
	t.pending = false
	t.active = false
}

func (t *Transition) Set(target float32, still bool) {
	if !t.initialized || still {
		t.Jump(target)
		return
	}
	if target == t.target {
		return
	}
	t.from = t.current
	t.target = target
	distance := max(target-t.from, t.from-target)
	t.duration = time.Duration(float64(theme.MotionEnter) * float64(distance))
	if t.duration == 0 {
		t.Jump(target)
		return
	}
	t.pending = true
	t.active = true
}

func (t *Transition) Value(gtx layout.Context, still bool) float32 {
	if !t.active {
		return t.target
	}
	if still {
		t.Jump(t.target)
		return t.target
	}
	if t.pending {
		t.start = gtx.Now
		t.pending = false
	}
	elapsed := max(0, gtx.Now.Sub(t.start))
	if elapsed >= t.duration {
		t.Jump(t.target)
		return t.target
	}
	gtx.Execute(op.InvalidateCmd{})
	u := EaseOut(float32(elapsed) / float32(t.duration))
	t.current = t.from + (t.target-t.from)*u
	return t.current
}

func (t *Transition) Active() bool {
	return t.active
}
