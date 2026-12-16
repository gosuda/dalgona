//go:build gui

package manage

import (
	"image"

	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type tone uint8

const (
	toneBody tone = iota
	toneDim
	toneHeading
	toneCode
	toneFailed
	toneWarning
	toneAdded
)

type variant uint8

const (
	quiet variant = iota
	secondary
	pointed
	destructive
)

var pointShown func(gtx layout.Context, a action)

type action struct {
	click   *widget.Clickable
	label   string
	variant variant
	off     bool
}

func (v variant) chromeKind() chrome.ButtonKind {
	switch v {
	case secondary:
		return chrome.ButtonSecondary
	case pointed:
		return chrome.ButtonPoint
	case destructive:
		return chrome.ButtonDestructive
	case quiet:
	}
	return chrome.ButtonQuiet
}

func styleFor(p theme.Palette, t tone) chrome.TextStyle {
	body := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
	switch t {
	case toneDim:
		body.Size, body.Leading, body.Color = theme.SizeSmall, theme.LeadingDescription, p.Dim
	case toneHeading:
		body = chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeLabel, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: p.Text}
	case toneCode:
		body = chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: p.Text}
	case toneFailed:
		body.Weight, body.Color = theme.WeightStrong, p.FailedText
	case toneWarning:
		body.Color = p.WarningText
	case toneAdded:
		body.Color = p.AddedText
	case toneBody:
	}
	return body
}

func say(gtx layout.Context, env scene, t tone, s string) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return chrome.DrawText(gtx, env.Shaper, styleFor(env.Theme.Palette(), t), s)
}

func sayer(env scene, t tone, s string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return say(gtx, env, t, s) }
}

func button(gtx layout.Context, env scene, a action) layout.Dimensions {
	p := env.Theme.Palette()
	gtx.Constraints.Min = image.Point{}
	if !a.off {
		env.owner.frame.Focusable(a.click)
	}
	if pointShown != nil && a.variant == pointed && !a.off {
		pointShown(gtx, a)
	}
	return chrome.Clickable(gtx, a.click, p.Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(a.label).Add(gtx.Ops)
		semantic.EnabledOp(!a.off).Add(gtx.Ops)
		dims := chrome.TextButtonFace(gtx, env.Shaper, chrome.TextButton{
			Click:    a.click,
			Label:    a.label,
			Kind:     a.variant.chromeKind(),
			Disabled: a.off,
			Still:    env.Still,
			Palette:  p,
			Hue:      env.Theme.Point(env.Thread.Thread),
		})
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: a.label, Disabled: a.off, Action: "activate"}, access.Actions{Click: a.click})
		return dims
	})
}

func clicked(gtx layout.Context, c *widget.Clickable, off bool) bool {
	hit := c.Clicked(gtx)
	return hit && !off
}

func flow(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	space := chrome.Dp(gtx, gap)
	room := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	x, y, line, width := 0, 0, 0, 0
	for _, w := range items {
		if w == nil {
			continue
		}
		call, dims := chrome.Record(child, w)
		if x > 0 && x+dims.Size.X > room {
			x, y, line = 0, y+line+space, 0
		}
		chrome.Place(gtx, image.Pt(x, y), call)
		x += dims.Size.X + space
		line = max(line, dims.Size.Y)
		width = max(width, x-space)
	}
	return layout.Dimensions{Size: image.Pt(width, y+line)}
}

func stack(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	space := chrome.Dp(gtx, gap)
	child := gtx
	child.Constraints.Min = image.Point{}
	child.Constraints.Max.Y = 1 << 24
	y, width := 0, 0
	for _, w := range items {
		if w == nil {
			continue
		}
		if y > 0 {
			y += space
		}
		call, dims := chrome.Record(child, w)
		chrome.Place(gtx, image.Pt(0, y), call)
		y += dims.Size.Y
		width = max(width, dims.Size.X)
	}
	return layout.Dimensions{Size: image.Pt(width, y)}
}

func buttons(env scene, actions ...action) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		items := make([]layout.Widget, 0, len(actions))
		for _, a := range actions {
			if a.click == nil {
				continue
			}
			items = append(items, func(gtx layout.Context) layout.Dimensions { return button(gtx, env, a) })
		}
		return flow(gtx, theme.Space3, items...)
	}
}

type toggle struct {
	click widget.Clickable
	on    bool
}

func (t *toggle) update(gtx layout.Context, off bool) bool {
	if clicked(gtx, &t.click, off) {
		t.on = !t.on
		return true
	}
	return false
}

func (t *toggle) layout(gtx layout.Context, env scene, label string, off bool) layout.Dimensions {
	p := env.Theme.Palette()
	gtx.Constraints.Min = image.Point{}
	if !off {
		env.owner.frame.Focusable(&t.click)
	}
	radius := chrome.Dp(gtx, theme.RadiusEdit)
	return chrome.Clickable(gtx, &t.click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		semantic.CheckBox.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		semantic.SelectedOp(t.on).Add(gtx.Ops)
		semantic.EnabledOp(!off).Add(gtx.Ops)
		box := chrome.Dp(gtx, theme.OptionMarkSize)
		mark := image.Rectangle{Max: image.Pt(box, box)}
		chrome.StrokeRRect(gtx, p.Strong, mark, radius, chrome.Dp(gtx, theme.BorderWidth))
		if t.on {
			inset := chrome.Dp(gtx, theme.Space1)
			chrome.FillRRect(gtx, p.Text, mark.Inset(inset), chrome.InnerRadius(radius, inset))
		}
		gap := chrome.Dp(gtx, theme.Space2)
		call, dims := chrome.Record(gtx, sayer(env, toneBody, label))
		height := max(box, dims.Size.Y, chrome.Dp(gtx, theme.TargetMin))
		chrome.Place(gtx, image.Pt(box+gap, (height-dims.Size.Y)/2), call)
		size := image.Pt(box+gap+dims.Size.X, height)
		access.Add(gtx, image.Rectangle{Max: size}, platform.SemanticNode{Role: platform.RoleCheckBox, Name: label, Checked: t.on, Disabled: off, Action: "toggle"}, access.Actions{Click: &t.click})
		return layout.Dimensions{Size: size}
	})
}

type field struct {
	editor  *editor.Editor
	source  *platform.EditorInput
	policy  textinput.Policy
	secret  bool
	refusal string
}

func newField(policy textinput.Policy, secret bool) *field {
	return &field{policy: policy, secret: secret}
}

func (f *field) ensure() *editor.Editor {
	if f.editor != nil {
		return f.editor
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(f.policy, textinput.Draft{}, source)
	if err != nil {
		f.refusal = refusalText(err)
		return nil
	}
	if f.secret {
		ed.Mask = '•'
	}
	f.editor, f.source = ed, source
	return ed
}

func (f *field) text() string {
	if f.editor == nil {
		return ""
	}
	return f.editor.Draft().Text
}

func (f *field) set(s string) {
	e := f.ensure()
	if e == nil {
		return
	}
	f.refusal = ""
	if err := e.SetDraft(textinput.Draft{Text: s, Selection: textinput.Range{Start: len(s), End: len(s)}}); err != nil {
		f.refusal = refusalText(err)
	}
}

func (f *field) update(gtx layout.Context, frame *panel.Frame) (changed, submitted bool) {
	e := f.ensure()
	for e != nil {
		ev, ok := e.Update(gtx)
		if !ok {
			break
		}
		switch ev.Kind {
		case editor.Change:
			f.refusal, changed = "", true
		case editor.Rejected:
			e.TakeRejected()
			f.refusal = refusalText(ev.Err)
		case editor.Submit:
			submitted = f.enter(e) || submitted
		case editor.Cancel:
			frame.RequestDismiss()
		case editor.Key:
		}
	}
	return changed, submitted
}

func (f *field) enter(e *editor.Editor) bool {
	if f.policy.Lines != textinput.MultiLine {
		return true
	}
	if err := e.Replace(e.Draft().Selection, "\n"); err != nil {
		e.TakeRejected()
		f.refusal = refusalText(err)
	}
	return false
}

func refusalText(err error) string {
	return "Not accepted: " + err.Error() + ". The previous text is kept."
}

func (f *field) layout(gtx layout.Context, env scene, label string, off bool) layout.Dimensions {
	p := env.Theme.Palette()
	gtx.Constraints.Min = image.Point{}
	labelCall, labelDims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, env.Shaper, styleFor(p, toneDim), label)
	})
	boxCall, boxDims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return f.box(gtx, env, p, off)
	})
	boxY := labelDims.Size.Y + chrome.Dp(gtx, theme.Space1)
	total := image.Pt(max(labelDims.Size.X, boxDims.Size.X), boxY+boxDims.Size.Y)
	field := func(gtx layout.Context) layout.Dimensions {
		area := clip.Rect{Max: total}.Push(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		labelCall.Add(gtx.Ops)
		chrome.Place(gtx, image.Pt(0, boxY), boxCall)
		f.registerField(gtx, total, label, off)
		area.Pop()
		if f.editor != nil && gtx.Focused(f.editor.Tag()) {
			defer op.Offset(image.Pt(0, boxY)).Push(gtx.Ops).Pop()
			chrome.FocusRing(gtx, p.Text, boxDims.Size, chrome.Dp(gtx, theme.RadiusControl))
		}
		return layout.Dimensions{Size: total}
	}
	return stack(gtx, theme.Space1, field, f.refusalLine(env))
}

func (f *field) registerField(gtx layout.Context, size image.Point, label string, off bool) {
	if f.editor == nil {
		return
	}
	role := platform.RoleTextField
	if f.secret {
		role = platform.RoleSecureField
	}
	n := platform.SemanticNode{ID: platform.NodeID(access.Path("field", label)), Role: role, Name: label, Description: f.refusal, Disabled: off, Action: "edit"}
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Editor: f.editor, Rejected: func(err error) { f.refusal = refusalText(err) }})
}

func (f *field) refusalLine(env scene) layout.Widget {
	if f.refusal == "" {
		return nil
	}
	return sayer(env, toneFailed, f.refusal)
}

func (f *field) box(gtx layout.Context, env scene, p theme.Palette, off bool) layout.Dimensions {
	e := f.ensure()
	if e == nil {
		return layout.Dimensions{}
	}
	f.source.Clipboard, f.source.Wake = env.Clipboard, env.Wake
	pad := chrome.Dp(gtx, theme.Space2)
	inline := chrome.Dp(gtx, theme.Space3)
	width := gtx.Constraints.Max.X
	inner := gtx
	inner.Constraints = layout.Constraints{Min: image.Pt(max(0, width-2*inline), 0), Max: image.Pt(max(0, width-2*inline), 1<<24)}
	if f.policy.Lines == textinput.SingleLine {
		inner.Constraints.Max.Y = chrome.Dp(gtx, theme.ControlHeight)
	}
	if off {
		inner = inner.Disabled()
	} else {
		env.owner.frame.Focusable(e.Tag())
	}
	in := styleFor(p, toneBody)
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return e.Layout(gtx, editor.Style{Shaper: env.Shaper, Font: giofont.Font{Typeface: in.Face}, Size: unit.Sp(theme.InputTextSize), Text: chrome.Material(gtx, p.Text), Selection: chrome.Material(gtx, p.Tone)})
	})
	size := image.Pt(width, max(dims.Size.Y+2*pad, chrome.Dp(gtx, theme.ControlHeight)))
	radius := chrome.Dp(gtx, theme.RadiusControl)
	bounds := image.Rectangle{Max: size}
	chrome.FillRRect(gtx, p.Surface, bounds, radius)
	chrome.StrokeRRect(gtx, p.Strong, bounds, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(inline, (size.Y-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: size}
}

type choice struct {
	clicks []widget.Clickable
}

func (c *choice) grow(n int) {
	if len(c.clicks) < n {
		c.clicks = append(c.clicks, make([]widget.Clickable, n-len(c.clicks))...)
	}
}

func (c *choice) picked(gtx layout.Context, n int) int {
	c.grow(n)
	at := -1
	for i := range n {
		if c.clicks[i].Clicked(gtx) {
			at = i
		}
	}
	return at
}

type optionSpec struct {
	click    *widget.Clickable
	label    string
	selected bool
	content  layout.Widget
}

func option(gtx layout.Context, env scene, spec optionSpec) layout.Dimensions {
	p := env.Theme.Palette()
	gtx.Constraints.Min = image.Point{}
	env.owner.frame.Focusable(spec.click)
	radius := chrome.Dp(gtx, theme.RadiusEdit)
	return chrome.Clickable(gtx, spec.click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(spec.label).Add(gtx.Ops)
		semantic.SelectedOp(spec.selected).Add(gtx.Ops)
		pad := chrome.Dp(gtx, theme.Space2)
		inner := gtx
		inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*pad)
		call, dims := chrome.Record(inner, spec.content)
		size := image.Pt(gtx.Constraints.Max.X, max(dims.Size.Y+2*pad, chrome.Dp(gtx, theme.TargetMin)))
		switch {
		case spec.selected:
			chrome.FillRRect(gtx, p.Tone, image.Rectangle{Max: size}, radius)
			chrome.FillRRect(gtx, p.Text, image.Rect(0, 0, chrome.Dp(gtx, theme.SelectionBarWidth), size.Y), 0)
		case spec.click.Hovered():
			chrome.RowHover(gtx, p, image.Rectangle{Max: size}, radius, false)
		}
		chrome.Place(gtx, image.Pt(pad, pad), call)
		n := platform.SemanticNode{ID: platform.NodeID(access.Path("option", spec.label)), Role: platform.RoleButton, Name: spec.label, Selectable: true, Selected: spec.selected, Action: "select"}
		access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Click: spec.click})
		return layout.Dimensions{Size: size}
	})
}
