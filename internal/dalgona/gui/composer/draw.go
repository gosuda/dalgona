//go:build gui

package composer

import (
	"image"
	"image/color"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func caption(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: c}
}

func small(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription, Tracking: theme.TrackingBody, Color: c}
}

type variant uint8

const (
	variantSecondary variant = iota
	variantPoint
	variantQuiet
	variantDestructive
)

func (v variant) chromeKind() chrome.ButtonKind {
	switch v {
	case variantPoint:
		return chrome.ButtonPoint
	case variantQuiet:
		return chrome.ButtonQuiet
	case variantDestructive:
		return chrome.ButtonDestructive
	case variantSecondary:
	}
	return chrome.ButtonSecondary
}

type control struct {
	click    *widget.Clickable
	label    string
	describe string
	reason   string
	variant  variant
	height   theme.Dp
	radius   theme.Dp
}

type dockLook struct {
	theme   theme.Name
	shaper  *text.Shaper
	palette theme.Palette
	point   theme.Hue
	still   bool
}

func region(gtx layout.Context, label string, call op.CallOp, dims layout.Dimensions) {
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(label).Add(gtx.Ops)
	call.Add(gtx.Ops)
}

func (c control) layout(gtx layout.Context, look dockLook) layout.Dimensions {
	radius := c.radius
	if radius == 0 {
		radius = theme.RadiusControl
	}
	return chrome.Clickable(gtx, c.click, look.palette.Text, chrome.Dp(gtx, radius), func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{Role: platform.RoleButton, Name: c.label, Description: c.describe, Reason: c.reason, Disabled: c.reason != "", Action: "activate"}
		n.Add(gtx.Ops)
		dims := chrome.TextButtonFace(gtx, look.shaper, chrome.TextButton{
			Click:    c.click,
			Label:    c.label,
			Kind:     c.variant.chromeKind(),
			Disabled: c.reason != "",
			Still:    look.still,
			Palette:  look.palette,
			Hue:      look.point,
			Height:   c.height,
			Radius:   c.radius,
		})
		access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Click: c.click})
		return dims
	})
}

func flow(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	space, width := chrome.Dp(gtx, gap), gtx.Constraints.Max.X
	var at image.Point
	lineHeight, used := 0, 0
	for _, w := range items {
		if w == nil {
			continue
		}
		itemGtx := gtx
		itemGtx.Constraints.Min = image.Point{}
		call, dims := chrome.Record(itemGtx, w)
		if at.X > 0 && at.X+dims.Size.X > width {
			at = image.Pt(0, at.Y+lineHeight+space)
			lineHeight = 0
		}
		chrome.Place(gtx, at, call)
		at.X += dims.Size.X + space
		lineHeight = max(lineHeight, dims.Size.Y)
		used = max(used, at.X-space)
	}
	if used == 0 {
		return layout.Dimensions{}
	}
	return layout.Dimensions{Size: image.Pt(min(width, used), at.Y+lineHeight)}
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
