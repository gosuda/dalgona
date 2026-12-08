//go:build gui

package transcript

import (
	"image"
	"image/color"

	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document/code"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func dp(gtx layout.Context, v theme.Dp) int {
	return chrome.Dp(gtx, v)
}

func prose(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: c}
}

func caption(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeSmall, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: c}
}

func mono(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: c}
}

func paintLabel(gtx layout.Context, shaper *text.Shaper, st chrome.TextStyle, txt string) layout.Dimensions {
	return chrome.PaintText(gtx, shaper, st, txt)
}

func label(gtx layout.Context, shaper *text.Shaper, st chrome.TextStyle, txt string) layout.Dimensions {
	return chrome.DrawText(gtx, shaper, st, txt)
}

func focusRing(gtx layout.Context, c color.NRGBA, size image.Point, radius int) {
	chrome.FocusRing(gtx, c, size, radius)
}

type control struct {
	shaper  *text.Shaper
	palette theme.Palette
	still   bool
}

func (c control) button(gtx layout.Context, click *widget.Clickable, name string, busy bool) layout.Dimensions {
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(name).Add(gtx.Ops)
		if busy {
			semantic.DescriptionOp("busy").Add(gtx.Ops)
		}
		dims := chrome.TextButtonFace(gtx, c.shaper, chrome.TextButton{
			Click:    click,
			Label:    name,
			Kind:     chrome.ButtonSecondary,
			Disabled: busy,
			Still:    c.still,
			Palette:  c.palette,
			Size:     theme.SizeSmall,
			Height:   theme.TargetMin,
			Inline:   theme.Space2,
		})
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: name, Disabled: busy, Action: "activate"}, access.Actions{Click: click})
		return dims
	})
}

func typography(scale float32) document.Typography {
	return document.Typography{
		Body:       giofont.Font{Typeface: platform.ProseFace},
		Heading:    giofont.Font{Typeface: platform.TitleFace, Weight: platform.FontWeight(theme.WeightTitle)},
		Mono:       giofont.Font{Typeface: platform.CodeFace},
		Size:       unit.Sp(theme.SizeBody),
		CodeSize:   unit.Sp(theme.SizeSmall),
		Headings:   [6]unit.Sp{18, 16, unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody)},
		LineHeight: theme.LeadingBody * scale,
		TabSpaces:  4,
		Indent:     unit.Dp(theme.Space5),
	}
}

func documentPalette(p theme.Palette, text color.NRGBA) document.Palette {
	selection := p.AccentText
	selection.A = 0x48
	pal := document.Palette{Text: text, Muted: p.Dim, Link: p.AccentText, Code: text, CodeBackground: p.Tone, Selection: selection, Rule: p.Line}
	pal.Token = func(kind code.Kind) color.NRGBA { return kind.Color(p) }
	return pal
}

func roleColor(p theme.Palette, role lineRole) color.NRGBA {
	switch role {
	case roleAdd:
		return p.AddedText
	case roleDelete, roleFailed:
		return p.FailedText
	case roleWarning:
		return p.WarningText
	case roleHunk, roleMeta, roleNote, roleDim, roleOmitted:
		return p.Dim
	case roleCurrent:
		return p.AccentText
	case roleText, roleFile, roleStrong:
	}
	return p.Text
}
