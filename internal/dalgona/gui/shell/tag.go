//go:build gui

package shell

import (
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const breathFrameInterval = 40 * time.Millisecond

func (t Tag) Layout(gtx layout.Context, env Env) layout.Dimensions {
	return drawTag(gtx, tagDraw{shaper: env.Shaper, name: env.Theme, hue: env.Theme.Point(env.Thread.Thread), tag: t, still: env.Still, inactive: env.Inactive})
}

type tagDraw struct {
	shaper   *text.Shaper
	name     theme.Name
	hue      theme.Hue
	tag      Tag
	still    bool
	inactive bool
}

func drawTag(gtx layout.Context, a tagDraw) layout.Dimensions {
	p := a.name.Palette()
	st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 1}
	if a.tag.Word == uilanguage.Failed {
		st.Weight, st.Color = theme.WeightStrong, p.FailedText
		return labelled(gtx, a.tag.Label(), func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, a.shaper, st, a.tag.Label()) })
	}
	var fill color.NRGBA
	switch {
	case a.tag.Word == uilanguage.Offline:
		st.Color = p.WarningText
	case a.tag.Word == uilanguage.Working && a.tag.Point:
		fill, st.Color = a.hue.Fill, a.hue.Ink
	}
	return labelled(gtx, a.tag.Label(), func(gtx layout.Context) layout.Dimensions {
		return tagBox(gtx, fill, func(gtx layout.Context) layout.Dimensions {
			if a.tag.Word != uilanguage.Working {
				return chrome.PaintText(gtx, a.shaper, st, a.tag.Label())
			}
			return liveContent(gtx, st, a)
		})
	})
}

func tagBox(gtx layout.Context, fill color.NRGBA, content layout.Widget) layout.Dimensions {
	pad := chrome.Dp(gtx, theme.Space2)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*pad)
	call, dims := chrome.Record(inner, content)
	size := image.Pt(max(chrome.Dp(gtx, theme.TagMinWidth), dims.Size.X+2*pad), max(chrome.Dp(gtx, theme.TagHeight), dims.Size.Y))
	if fill.A > 0 {
		chrome.FillRRect(gtx, fill, image.Rectangle{Max: size}, chrome.Dp(gtx, theme.RadiusTag))
	}
	chrome.Place(gtx, image.Pt(pad, (size.Y-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: size}
}

func liveContent(gtx layout.Context, st chrome.TextStyle, a tagDraw) layout.Dimensions {
	t := a.tag
	clock := liveClock(gtx.Now, t)
	alpha := float32(1)
	switch {
	case a.still || a.inactive:
		if clock != "" {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second)})
		}
	default:
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(breathFrameInterval)})
		alpha = breath(gtx.Now)
	}
	return row(gtx, theme.Space2,
		func(gtx layout.Context) layout.Dimensions { return dot(gtx, st.Color, alpha) },
		func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, a.shaper, st, t.Label()) },
		func(gtx layout.Context) layout.Dimensions { return elapsedField(gtx, a.shaper, st, clock) },
	)
}

func liveClock(now time.Time, t Tag) string {
	if !t.Retry.IsZero() {
		return formatRetry(t.Retry.Sub(now))
	}
	if t.Started.IsZero() {
		return ""
	}
	return formatDuration(max(0, now.Sub(t.Started)).Truncate(time.Second))
}

func elapsedField(gtx layout.Context, shaper *text.Shaper, st chrome.TextStyle, clock string) layout.Dimensions {
	st.Tracking = 0
	widthGtx := gtx
	widthGtx.Constraints.Min = image.Point{}
	_, digits := chrome.Record(widthGtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, shaper, st, strings.Repeat("0", theme.ElapsedWidthChars))
	})
	field := gtx
	field.Constraints.Min.X = min(digits.Size.X, gtx.Constraints.Max.X)
	st.Align = text.End
	return chrome.PaintText(field, shaper, st, clock)
}

func dot(gtx layout.Context, c color.NRGBA, alpha float32) layout.Dimensions {
	size := chrome.Dp(gtx, theme.DotSize)
	c.A = uint8(float32(c.A) * alpha)
	chrome.FillRRect(gtx, c, image.Rect(0, 0, size, size), size/2)
	return layout.Dimensions{Size: image.Pt(size, size)}
}

func breath(now time.Time) float32 {
	cycle := theme.MotionBreath
	phase := float64(now.UnixNano()%int64(cycle)) / float64(cycle)
	swing := 2 * phase
	if phase > 0.5 {
		swing = 2 - 2*phase
	}
	return 1 - (1-theme.BreathFloor)*easeInOut(float32(swing))
}

func easeInOut(x float32) float32 {
	lo, hi := 0.0, 1.0
	for range 24 {
		mid := (lo + hi) / 2
		if bezier(mid, 0.42, 0.58) < float64(x) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return float32(bezier((lo+hi)/2, 0, 1))
}

func bezier(t, p1, p2 float64) float64 {
	u := 1 - t
	return 3*u*u*t*p1 + 3*u*t*t*p2 + t*t*t
}
