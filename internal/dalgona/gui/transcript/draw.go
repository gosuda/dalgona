//go:build gui

package transcript

import (
	"image"
	"image/color"

	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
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

type quietButtonSpec struct {
	click      *widget.Clickable
	label      string
	semantic   string
	tooltip    string
	tip        *chrome.Tooltip
	ink        color.NRGBA
	above      bool
	alignRight bool
	disabled   bool
	hidden     bool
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

type control struct {
	shaper  *text.Shaper
	palette theme.Palette
	still   bool
}

func (c control) button(gtx layout.Context, click *widget.Clickable, name string, busy bool) layout.Dimensions {
	return chrome.Clickable(gtx, click, c.palette.Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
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

func (c control) quietButton(gtx layout.Context, spec quietButtonSpec) layout.Dimensions {
	semName := spec.semantic
	if semName == "" {
		semName = spec.label
	}
	pal := c.palette
	if spec.ink.A > 0 {
		pal.Dim, pal.Text = spec.ink, spec.ink
	}
	draw := func(gtx layout.Context) layout.Dimensions {
		return c.drawQuietButton(gtx, spec, semName, pal)
	}
	if spec.tip == nil || spec.tooltip == "" || spec.hidden {
		return draw(gtx)
	}
	return spec.tip.Layout(gtx, chrome.TooltipSpec{
		Shaper:     c.shaper,
		Palette:    c.palette,
		Text:       spec.tooltip,
		Hovered:    !spec.disabled && spec.click.Hovered(),
		Focused:    !spec.disabled && gtx.Focused(spec.click),
		Above:      spec.above,
		AlignRight: spec.alignRight,
	}, draw)
}

func (c control) drawQuietButton(gtx layout.Context, spec quietButtonSpec, semName string, pal theme.Palette) layout.Dimensions {
	dims := spec.click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(semName).Add(gtx.Ops)
		macro := op.Record(gtx.Ops)
		dims := chrome.TextButtonFace(gtx, c.shaper, chrome.TextButton{
			Click:    spec.click,
			Label:    spec.label,
			Kind:     chrome.ButtonQuiet,
			Disabled: spec.disabled,
			Still:    c.still || spec.hidden,
			Palette:  pal,
			Size:     theme.SizeCaption,
			Height:   theme.TargetMin,
			Radius:   theme.RadiusEdit,
			Inline:   theme.Space2,
		})
		call := macro.Stop()
		if !spec.hidden {
			call.Add(gtx.Ops)
		}
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: semName, Disabled: spec.disabled, Action: "activate"}, access.Actions{Click: spec.click})
		return dims
	})
	if !spec.hidden && gtx.Focused(spec.click) {
		chrome.FocusRing(gtx, pal.Text, dims.Size, chrome.Dp(gtx, theme.RadiusEdit))
	}
	return dims
}

func typography(scale float32) document.Typography {
	return document.Typography{
		Body:              giofont.Font{Typeface: platform.ProseFace},
		Heading:           giofont.Font{Typeface: platform.TitleFace, Weight: platform.FontWeight(theme.WeightTitle)},
		Mono:              giofont.Font{Typeface: platform.CodeFace},
		Size:              unit.Sp(theme.SizeBody),
		CodeSize:          unit.Sp(theme.SizeSmall),
		Headings:          [6]unit.Sp{unit.Sp(theme.SizeHeading), unit.Sp((theme.SizeHeading + theme.InputTextSize) / 2), unit.Sp(theme.InputTextSize), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody)},
		LineHeight:        theme.LeadingBody * scale,
		HeadingLineHeight: theme.LeadingQuestion * scale,
		TabSpaces:         4,
		Indent:            unit.Dp(theme.Space5),
		NoWrapCode:        true,
	}
}

func documentPalette(p theme.Palette, text color.NRGBA) document.Palette {
	selection := p.AccentText
	selection.A = 0x48
	pal := document.Palette{
		Text: text, Muted: p.Dim, Link: p.AccentText, Code: text,
		CodeBackground: p.Tone, TableHeader: p.Tone, TableSurface: p.Surface,
		Selection: selection, Rule: p.Line,
	}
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
