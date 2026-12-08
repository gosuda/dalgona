//go:build gui

package panel

import (
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func bodyText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
}

func noteText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription, Tracking: theme.TrackingBody, Color: p.Dim}
}

func failureText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightStrong, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.FailedText}
}

func legendText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeLabel, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: p.Text}
}

func titleText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle, Leading: theme.LeadingCardTitle, Tracking: theme.TrackingDisplay, Color: p.Text}
}

func codeText(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: p.Text}
}

func dpUnit(v theme.Dp) unit.Dp {
	return unit.Dp(v)
}

func announced(gtx layout.Context, shaper *text.Shaper, st chrome.TextStyle, txt string) layout.Dimensions {
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, st, txt) })
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.DescriptionOp("alert").Add(gtx.Ops)
	call.Add(gtx.Ops)
	return dims
}

func (s *scene) text(st chrome.TextStyle, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.env.Shaper, st, txt) }
}

func (s *scene) para(txt string) layout.Widget { return s.text(bodyText(s.env.Theme.Palette()), txt) }

func (s *scene) note(txt string) layout.Widget { return s.text(noteText(s.env.Theme.Palette()), txt) }

func (s *scene) legend(txt string) layout.Widget {
	return s.text(legendText(s.env.Theme.Palette()), txt)
}

func (s *scene) code(txt string) layout.Widget { return s.text(codeText(s.env.Theme.Palette()), txt) }

func (s *scene) alert(txt string) layout.Widget {
	st := failureText(s.env.Theme.Palette())
	return func(gtx layout.Context) layout.Dimensions { return announced(gtx, s.env.Shaper, st, txt) }
}

const themeOptionIndent = theme.OptionMarkColumn + theme.OptionGap
