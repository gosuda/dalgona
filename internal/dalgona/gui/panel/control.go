//go:build gui

package panel

import (
	"image"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Kind uint8

const (
	Point Kind = iota
	Secondary
	Quiet
	Destructive
)

func (k Kind) chromeKind() chrome.ButtonKind {
	switch k {
	case Point:
		return chrome.ButtonPoint
	case Secondary:
		return chrome.ButtonSecondary
	case Destructive:
		return chrome.ButtonDestructive
	case Quiet:
	}
	return chrome.ButtonQuiet
}

type Button struct {
	widget.Clickable
	Busy     string
	Disabled bool
}

func (b *Button) Clicked(gtx layout.Context) bool {
	clicked := b.Clickable.Clicked(gtx)
	return clicked && b.Busy == "" && !b.Disabled
}

func (b *Button) Layout(gtx layout.Context, f *Frame, env shell.Env, label string, kind Kind) layout.Dimensions {
	if env.Docked && kind == Point {
		kind = Secondary
	}
	shown := label
	if b.Busy != "" {
		shown = b.Busy
	}
	inactive := b.Busy != "" || b.Disabled
	if !inactive {
		f.Focusable(&b.Clickable)
	}
	dims := chrome.Clickable(gtx, &b.Clickable, env.Theme.Palette().Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(shown).Add(gtx.Ops)
		semantic.EnabledOp(!inactive).Add(gtx.Ops)
		if b.Busy != "" {
			semantic.DescriptionOp("Working").Add(gtx.Ops)
		}
		return chrome.TextButtonFace(gtx, env.Shaper, chrome.TextButton{
			Click:    &b.Clickable,
			Label:    shown,
			Kind:     kind.chromeKind(),
			Disabled: inactive,
			Still:    env.Still,
			Palette:  env.Theme.Palette(),
			Hue:      env.Theme.Point(env.Thread.Thread),
		})
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: shown, Disabled: inactive, Reason: b.Busy, Action: "activate"}, access.Actions{Click: &b.Clickable})
	return dims
}

type Choice struct {
	widget.Clickable
}

type Option struct {
	Label       string
	Description string
	Marker      string
	Selected    bool
	Disabled    bool
}

func (c *Choice) Layout(gtx layout.Context, f *Frame, env shell.Env, o Option) layout.Dimensions {
	return c.mark(gtx, f, env, o, semantic.RadioButton)
}

type Check struct {
	widget.Clickable
}

func (c *Check) Layout(gtx layout.Context, f *Frame, env shell.Env, o Option) layout.Dimensions {
	return (*Choice)(c).mark(gtx, f, env, o, semantic.CheckBox)
}

func (c *Check) Clicked(gtx layout.Context) bool { return c.Clickable.Clicked(gtx) }

func (c *Choice) Item(gtx layout.Context, f *Frame, env shell.Env, o Option) layout.Dimensions {
	return c.mark(gtx, f, env, o, semantic.Button)
}

func (c *Choice) mark(gtx layout.Context, f *Frame, env shell.Env, o Option, class semantic.ClassOp) layout.Dimensions {
	o.Label = textinput.Escaped(o.Label)
	o.Description = textinput.Escaped(o.Description)
	if !o.Disabled {
		f.Focusable(&c.Clickable)
	}
	dims := chrome.Clickable(gtx, &c.Clickable, env.Theme.Palette().Text, chrome.Dp(gtx, theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
		class.Add(gtx.Ops)
		semantic.LabelOp(optionName(o)).Add(gtx.Ops)
		semantic.SelectedOp(o.Selected).Add(gtx.Ops)
		semantic.EnabledOp(!o.Disabled).Add(gtx.Ops)
		if o.Description != "" {
			semantic.DescriptionOp(o.Description).Add(gtx.Ops)
		}
		return c.row(gtx, env, o, class)
	})
	role := platform.RoleButton
	switch class {
	case semantic.RadioButton:
		role = platform.RoleRadioButton
	case semantic.CheckBox:
		role = platform.RoleCheckBox
	case semantic.Unknown, semantic.Button, semantic.Editor, semantic.Switch:
	}
	n := platform.SemanticNode{Role: role, Name: optionName(o), Description: o.Description, Disabled: o.Disabled, Action: "select"}
	if role == platform.RoleButton {
		n.Selectable, n.Selected = true, o.Selected
	} else {
		n.Checked = o.Selected
	}
	access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Click: &c.Clickable})
	return dims
}

func optionName(o Option) string {
	if o.Marker == "" {
		return o.Label
	}
	return o.Label + " " + o.Marker
}

func (c *Choice) row(gtx layout.Context, env shell.Env, o Option, class semantic.ClassOp) layout.Dimensions {
	p := env.Theme.Palette()
	column := chrome.Dp(gtx, theme.OptionMarkColumn) + chrome.Dp(gtx, theme.OptionGap)
	if class == semantic.Button {
		column = 0
	}
	pad := chrome.Dp(gtx, theme.OptionPaddingBlock)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-column)
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return optionText(gtx, env, o) })
	height := max(dims.Size.Y+2*pad, chrome.Dp(gtx, theme.TargetMin))
	size := image.Pt(gtx.Constraints.Max.X, height)
	radius := chrome.Dp(gtx, theme.RadiusTag)
	if !o.Disabled && c.Hovered() {
		chrome.RowHover(gtx, p, image.Rectangle{Max: size}, radius, false)
	}
	if class != semantic.Button {
		markSize := chrome.Dp(gtx, theme.OptionMarkSize)
		c.drawMark(gtx, p, image.Pt(0, pad+(min(dims.Size.Y, markSize*2)-markSize)/2), markShape{size: markSize, filled: o.Selected, round: class == semantic.RadioButton})
	}
	chrome.Place(gtx, image.Pt(column, pad), call)
	return layout.Dimensions{Size: size}
}

type markShape struct {
	size   int
	filled bool
	round  bool
}

func (c *Choice) drawMark(gtx layout.Context, p theme.Palette, at image.Point, m markShape) {
	radius := chrome.Dp(gtx, theme.RadiusEdit)
	if m.round {
		radius = m.size / 2
	}
	r := image.Rectangle{Min: at, Max: at.Add(image.Pt(m.size, m.size))}
	chrome.StrokeRRect(gtx, p.Strong, r, radius, chrome.Dp(gtx, theme.BorderWidth))
	if !m.filled {
		return
	}
	inset := m.size / 4
	dot := image.Rectangle{Min: r.Min.Add(image.Pt(inset, inset)), Max: r.Max.Sub(image.Pt(inset, inset))}
	chrome.FillRRect(gtx, p.Text, dot, chrome.InnerRadius(radius, inset))
}

func optionText(gtx layout.Context, env shell.Env, o Option) layout.Dimensions {
	p := env.Theme.Palette()
	label := bodyText(p)
	if o.Disabled {
		label.Color = p.Dim
	}
	children := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, env.Shaper, label, o.Label) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return marker(gtx, env, o.Marker) }),
		)
	})}
	if o.Description != "" {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, env.Shaper, noteText(p), o.Description)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func marker(gtx layout.Context, env shell.Env, text string) layout.Dimensions {
	if text == "" {
		return layout.Dimensions{}
	}
	return layout.Inset{Left: dpUnit(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		st := noteText(env.Theme.Palette())
		st.Size, st.Tracking = theme.SizeCaption, theme.TrackingCaption
		return chrome.PaintText(gtx, env.Shaper, st, text)
	})
}
