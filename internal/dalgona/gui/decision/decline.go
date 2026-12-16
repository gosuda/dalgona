//go:build gui

package decision

import (
	"image"
	"strings"

	giofont "gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	declineToggleLabel = "Decline with note…"
	declineSubmitLabel = "Decline with note"
	declinePlaceholder = "Optional note for the agent…"
)

func (c *card) supportsDeclineNote() bool {
	return c.details.approval() || c.details.kind == kindPermission
}

func (c *card) declineNote() string {
	if !c.declineOpen || c.declineEd == nil {
		return ""
	}
	return strings.TrimSpace(c.declineEd.Draft().Text)
}

func (c *card) declineFieldFocused(gtx layout.Context) bool {
	return c.declineOpen && c.declineEd != nil && gtx.Focused(c.declineEd.Tag())
}

func (c *card) ensureDeclineEditor() {
	if c.declineEd != nil {
		return
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(textinput.Answer, textinput.Draft{}, source)
	if err == nil {
		c.declineEd, c.declineInput = ed, source
	}
}

func (d *Dock) updateDecline(gtx layout.Context, env shell.Env, p pending, c *card) {
	if !c.supportsDeclineNote() {
		return
	}
	if c.declineToggle.Clicked(gtx) && c.open(p) {
		c.toggleDecline(gtx)
	}
	if !c.declineOpen || c.declineEd == nil {
		return
	}
	c.declineInput.Clipboard, c.declineInput.Wake = env.Clipboard, env.Wake
	if !c.open(p) {
		return
	}
	if c.declineSend.Clicked(gtx) {
		d.submitDecline(env, p, c)
		return
	}
	d.drainDeclineEditor(gtx, env, p, c)
}

func (c *card) toggleDecline(gtx layout.Context) {
	c.declineOpen = !c.declineOpen
	if !c.declineOpen {
		return
	}
	c.ensureDeclineEditor()
	if c.declineEd != nil {
		gtx.Execute(key.FocusCmd{Tag: c.declineEd.Tag()})
	}
}

func (d *Dock) drainDeclineEditor(gtx layout.Context, env shell.Env, p pending, c *card) {
	for {
		ev, ok := c.declineEd.Update(gtx)
		if !ok {
			return
		}
		switch ev.Kind {
		case editor.Submit:
			d.submitDecline(env, p, c)
			return
		case editor.Cancel:
			c.declineOpen = false
			gtx.Execute(key.FocusCmd{Tag: &c.title})
			return
		case editor.Change, editor.Key, editor.Rejected:
		}
	}
}

func (d *Dock) submitDecline(env shell.Env, p pending, c *card) {
	for _, a := range c.actions(p) {
		if a.label == "Decline" && a.reason == "" {
			d.act(env, p, c, a)
			return
		}
	}
}

func (d *Dock) steerDeclineNote(env shell.Env, p pending, c *card) {
	note := c.declineNote()
	if note == "" {
		return
	}
	key := state.DraftKey{Endpoint: p.view.Key.Thread.Endpoint, Window: env.Window, Thread: p.view.Key.Thread.Thread}
	env.Submit(state.Steer{Key: key, Draft: state.Draft{Text: note}})
}

func (d *Dock) declineSection(ps paints, f frame) layout.Widget {
	c := f.card
	if !c.supportsDeclineNote() || !c.open(f.pending) {
		return nil
	}
	if !c.declineOpen {
		b := button{click: &c.declineToggle, label: declineToggleLabel, variant: variantQuiet, height: theme.TagHeight, size: theme.SizeCaption}
		return func(gtx layout.Context) layout.Dimensions { return b.layout(sized(gtx), ps) }
	}
	c.ensureDeclineEditor()
	if c.declineEd == nil {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions { return d.declineEditorRow(gtx, ps, c) }
}

func (d *Dock) declineEditorRow(gtx layout.Context, ps paints, c *card) layout.Dimensions {
	send := button{click: &c.declineSend, label: declineSubmitLabel, variant: variantSecondary, height: theme.FieldActionHeight, size: theme.SizeSmall}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return d.declineField(gtx, ps, c) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return send.layout(sized(gtx), ps) }),
	)
}

func (d *Dock) declineField(gtx layout.Context, ps paints, c *card) layout.Dimensions {
	p := ps.palette
	padX, padY := chrome.Dp(gtx, theme.Space3), chrome.Dp(gtx, theme.Space2)
	width := gtx.Constraints.Max.X
	inner := sized(gtx)
	inner.Constraints.Min.X = max(0, width-2*padX)
	inner.Constraints.Max.X = inner.Constraints.Min.X
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return c.declineEd.Layout(gtx, editor.Style{
			Shaper:          ps.shaper,
			Font:            giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size:            unit.Sp(theme.InputTextSize),
			Text:            chrome.Material(gtx, p.Text),
			Selection:       chrome.Material(gtx, selectionTint(p)),
			Placeholder:     declinePlaceholder,
			PlaceholderText: chrome.Material(gtx, p.Dim),
		})
	})
	size := image.Pt(width, max(chrome.Dp(gtx, theme.FieldActionHeight), dims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.FillRRect(gtx, p.Surface, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-dims.Size.Y)/2), call)
	area := clip.Rect{Min: image.Pt(padX, padY), Max: image.Pt(padX+dims.Size.X, padY+dims.Size.Y)}.Push(gtx.Ops)
	n := platform.SemanticNode{ID: "decline-note", Role: platform.RoleTextField, Name: "Decline note", Placeholder: declinePlaceholder, Action: "edit"}
	n.Add(gtx.Ops)
	area.Pop()
	if gtx.Focused(c.declineEd.Tag()) {
		chrome.FocusRing(gtx, p.Text, size, radius)
	}
	access.Add(gtx, box, n, access.Actions{Editor: c.declineEd})
	return layout.Dimensions{Size: size}
}
