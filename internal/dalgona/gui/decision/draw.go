//go:build gui

package decision

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func dp(gtx layout.Context, v theme.Dp) int { return chrome.Dp(gtx, v) }

func drawText(gtx layout.Context, shaper *text.Shaper, st chrome.TextStyle, txt string) layout.Dimensions {
	return chrome.PaintText(gtx, shaper, st, txt)
}

func prose(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingReason, Tracking: theme.TrackingBody, Color: c}
}

func small(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription, Tracking: theme.TrackingBody, Color: c}
}

func label(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightTitle, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: c}
}

func mono(c color.NRGBA, size theme.Sp) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: size, Leading: theme.LeadingCode, Color: c, Wrap: text.WrapGraphemes}
}

func focusRing(gtx layout.Context, c color.NRGBA, size image.Point, radius int) {
	chrome.FocusRing(gtx, c, size, radius)
}

func column(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	children := make([]layout.FlexChild, 0, 2*len(items))
	for _, w := range items {
		if w == nil {
			continue
		}
		if len(children) > 0 {
			children = append(children, layout.Rigid(layout.Spacer{Height: unit.Dp(gap)}.Layout))
		}
		children = append(children, layout.Rigid(w))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func sized(gtx layout.Context) layout.Context {
	gtx.Constraints.Min = image.Point{}
	return gtx
}

func selectionTint(p theme.Palette) color.NRGBA {
	c := p.Strong
	c.A = 0x66
	return c
}
