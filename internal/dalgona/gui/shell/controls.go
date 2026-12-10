//go:build gui

package shell

import (
	"cmp"
	"image"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type variant uint8

const (
	quiet variant = iota
	secondary
	pointed
	destructive
)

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

type button struct {
	click      *widget.Clickable
	label      string
	display    string
	variant    variant
	busy       bool
	still      bool
	hue        theme.Hue
	note       string
	id         platform.NodeID
	role       platform.Role
	expandable bool
	expanded   bool
	reason     string
	wide       int
	radius     theme.Dp
}

func (b button) off() bool { return b.busy || b.reason != "" }

func (b button) text() string {
	base := cmp.Or(b.display, b.label)
	if b.reason == "" {
		return base
	}
	return base + " · " + b.reason
}

func (b button) look(p theme.Palette) chrome.ButtonLook {
	return chrome.ResolveButtonLook(b.variant.chromeKind(), b.off(), false, p, b.hue)
}

func (b button) width(gtx layout.Context, shaper *text.Shaper, p theme.Palette) int {
	look := b.look(p)
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeLabel,
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: look.Ink, MaxLines: 1,
	}
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*chrome.Dp(gtx, look.Inline))
	_, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, shaper, st, b.text())
	})
	return dims.Size.X + 2*chrome.Dp(gtx, look.Inline)
}

func drawButton(gtx layout.Context, shaper *text.Shaper, p theme.Palette, b button) layout.Dimensions {
	radius := b.radius
	if radius == 0 {
		radius = theme.RadiusControl
	}
	dims := chrome.Clickable(gtx, b.click, p.Text, chrome.Dp(gtx, radius), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(b.label).Add(gtx.Ops)
		semantic.EnabledOp(!b.off()).Add(gtx.Ops)
		if note := cmp.Or(b.note, b.reason); note != "" {
			semantic.DescriptionOp(note).Add(gtx.Ops)
		}
		return chrome.TextButtonFace(gtx, shaper, chrome.TextButton{
			Click:    b.click,
			Label:    b.text(),
			Kind:     b.variant.chromeKind(),
			Disabled: b.off(),
			Still:    b.still,
			Palette:  p,
			Hue:      b.hue,
			Radius:   b.radius,
			MinWidth: b.wide,
		})
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, b.semantic(), access.Actions{Click: b.click})
	return dims
}

func (b button) semantic() platform.SemanticNode {
	role := b.role
	if role == 0 {
		role = platform.RoleButton
	}
	return platform.SemanticNode{ID: b.id, Role: role, Name: b.label, Description: b.note, Reason: b.reason, Disabled: b.off(), Action: "activate", Expandable: b.expandable, Expanded: b.expanded}
}

func pressed(gtx layout.Context, c *widget.Clickable, busy bool) bool {
	clicked := c.Clicked(gtx)
	return clicked && !busy
}

func row(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	children := make([]layout.FlexChild, 0, 2*len(items))
	for i, w := range items {
		if i > 0 {
			children = append(children, layout.Rigid(layout.Spacer{Width: logical(gap)}.Layout))
		}
		children = append(children, layout.Rigid(w))
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

type wrappedItem struct {
	x    int
	dims layout.Dimensions
	call op.CallOp
}

func wrapRow(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	space := chrome.Dp(gtx, gap)
	room := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	x, y, lineH, width := 0, 0, 0, 0
	var line []wrappedItem
	flush := func() {
		for _, it := range line {
			chrome.Place(gtx, image.Pt(it.x, y+(lineH-it.dims.Size.Y)/2), it.call)
		}
		line = line[:0]
	}
	for _, w := range items {
		call, dims := chrome.Record(child, w)
		if x > 0 && x+dims.Size.X > room {
			flush()
			x, y, lineH = 0, y+lineH+space, 0
		}
		line = append(line, wrappedItem{x: x, dims: dims, call: call})
		x += dims.Size.X + space
		lineH = max(lineH, dims.Size.Y)
		width = max(width, x-space)
	}
	flush()
	return layout.Dimensions{Size: image.Pt(width, y+lineH)}
}
