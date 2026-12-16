//go:build gui

package panel

import (
	"errors"
	"image"
	"image/color"
	"strconv"

	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const secretMask = '•'

var faultNotices = map[textinput.Reason]string{
	textinput.InvalidEncoding:     "This text has an incomplete character. Retype the last character.",
	textinput.DisallowedControl:   "This text has a NUL character. Remove it to continue.",
	textinput.LineBreakNotAllowed: "This field takes one line. Paste or drop text without line breaks.",
}

func faultNotice(err error, policy textinput.Policy) string {
	var reason textinput.Reason
	if !errors.As(err, &reason) {
		return err.Error()
	}
	if reason == textinput.TextTooLarge {
		return "This text is over the " + strconv.Itoa(policy.Limit.Max) + " " + unitName(policy.Limit.Unit) + " limit. Shorten it to continue."
	}
	if notice, ok := faultNotices[reason]; ok {
		return notice
	}
	return string(reason)
}

func unitName(u textinput.Unit) string {
	if u == textinput.Bytes {
		return "byte"
	}
	return "character"
}

type field struct {
	editor *editor.Editor
	source *platform.EditorInput
	label  string
	hint   string
	policy textinput.Policy
	secret bool
	fault  string
}

type fieldEvents struct {
	submit, changed bool
}

func newField(label string, policy textinput.Policy) field {
	return field{label: label, policy: policy}
}

func (f *field) ensure() *editor.Editor {
	if f.editor != nil {
		return f.editor
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(f.policy, textinput.Draft{}, source)
	if err != nil {
		f.fault = err.Error()
		return nil
	}
	if f.secret {
		ed.Mask = secretMask
	}
	f.editor, f.source = ed, source
	return ed
}

func (f *field) focused(gtx layout.Context) bool {
	return f.editor != nil && gtx.Focused(f.editor.Tag())
}

func (f *field) text() string {
	if f.editor == nil {
		return ""
	}
	return f.editor.Draft().Text
}

func (f *field) clear() {
	if f.editor == nil {
		return
	}
	if err := f.editor.SetDraft(textinput.Draft{}); err != nil {
		f.editor, f.source = nil, nil
	}
	f.fault = ""
}

func (f *field) update(gtx layout.Context, frame *Frame) fieldEvents {
	var out fieldEvents
	e := f.ensure()
	if e == nil {
		return out
	}
	for {
		ev, ok := e.Update(gtx)
		if !ok {
			return out
		}
		switch ev.Kind {
		case editor.Change:
			f.fault, out.changed = "", true
		case editor.Rejected:
			e.TakeRejected()
			f.fault = faultNotice(ev.Err, f.policy)
		case editor.Submit:
			out.submit = true
		case editor.Cancel:
			frame.RequestDismiss()
		case editor.Key:
		}
	}
}

func (f *field) layout(gtx layout.Context, s *scene) layout.Dimensions {
	e := f.ensure()
	p := s.env.Theme.Palette()
	children := []layout.FlexChild{layout.Rigid(s.legend(f.label))}
	if e != nil {
		f.source.Clipboard, f.source.Wake = s.env.Clipboard, s.env.Wake
		s.frame.Focusable(e.Tag())
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return f.box(gtx, s, e) }))
	}
	if f.fault != "" {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			dims := chrome.DrawText(gtx, s.env.Shaper, failureText(p), f.fault)
			if e != nil {
				id := access.Path("error", f.label)
				access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{ID: platform.NodeID(id), Role: platform.RoleError, Name: f.fault, Target: access.ID(gtx, f.semanticID())}, access.Actions{})
			}
			return dims
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (f *field) box(gtx layout.Context, s *scene, e *editor.Editor) layout.Dimensions {
	p := s.env.Theme.Palette()
	padX, padY := chrome.Dp(gtx, theme.Space3), chrome.Dp(gtx, theme.Space2)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y)}
	inner.Constraints.Min.X = inner.Constraints.Max.X
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(f.label).Add(gtx.Ops)
		if f.hint != "" {
			semantic.DescriptionOp(f.hint).Add(gtx.Ops)
		}
		return e.Layout(gtx, editor.Style{
			Shaper: s.env.Shaper, Font: giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size: unit.Sp(theme.InputTextSize), Text: chrome.Material(gtx, p.Text), Selection: chrome.Material(gtx, selectionTint(p)),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(dims.Size.Y+2*padY, chrome.Dp(gtx, theme.ControlHeight)))
	radius := chrome.Dp(gtx, theme.RadiusControl)
	box := image.Rectangle{Max: size}
	chrome.FillRRect(gtx, p.Canvas, box, radius)
	edge := p.Strong
	if f.fault != "" {
		edge = p.FailedText
	}
	chrome.StrokeRRect(gtx, edge, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-dims.Size.Y)/2), call)
	if gtx.Focused(e.Tag()) {
		chrome.FocusRing(gtx, p.Text, size, radius)
	}
	f.recordField(gtx, size, e)
	return layout.Dimensions{Size: size}
}

func (f *field) semanticID() string { return access.Path("field", f.label) }

func (f *field) recordField(gtx layout.Context, size image.Point, e *editor.Editor) {
	role := platform.RoleTextField
	if f.secret {
		role = platform.RoleSecureField
	}
	description := f.fault
	if description != "" && f.hint != "" {
		description += " "
	}
	n := platform.SemanticNode{ID: platform.NodeID(f.semanticID()), Role: role, Name: f.label, Description: description + f.hint, Action: "edit"}
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Editor: e, Rejected: func(err error) { f.fault = faultNotice(err, f.policy) }})
}

func selectionTint(p theme.Palette) color.NRGBA {
	c := p.Strong
	c.A = 0x66
	return c
}
