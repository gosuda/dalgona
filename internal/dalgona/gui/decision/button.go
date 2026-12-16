//go:build gui

package decision

import (
	"image"
	"image/color"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type variant uint8

const (
	variantDecision variant = iota
	variantPoint
	variantQuiet
	variantDestructive
	variantSecondary
)

func kindOf(v variant) chrome.ButtonKind {
	switch v {
	case variantPoint:
		return chrome.ButtonPoint
	case variantQuiet:
		return chrome.ButtonQuiet
	case variantDestructive:
		return chrome.ButtonDestructive
	case variantSecondary:
		return chrome.ButtonSecondary
	case variantDecision:
	}
	return chrome.ButtonDecision
}

func inlinePad(v variant) theme.Dp {
	if v == variantQuiet {
		return theme.Space3
	}
	return theme.DecisionPadding
}

type shortcut struct {
	glyph string
	name  key.Name
	about string
}

var (
	shortcutAccept  = shortcut{glyph: "y", name: "Y", about: "Shortcut y"}
	shortcutSession = shortcut{glyph: "a", name: "A", about: "Shortcut a"}
	shortcutDecline = shortcut{glyph: "n", name: "N", about: "Shortcut n"}
	shortcutEscape  = shortcut{glyph: "esc", name: key.NameEscape, about: "Shortcut Escape"}
)

type button struct {
	click   *widget.Clickable
	label   string
	key     shortcut
	variant variant
	reason  string
	height  theme.Dp
	size    theme.Sp
	stretch bool
	wrap    bool
}

type paints struct {
	shaper  *text.Shaper
	theme   theme.Name
	palette theme.Palette
	point   theme.Hue
	still   bool
}

func (b button) layout(gtx layout.Context, ps paints) layout.Dimensions {
	disabled := b.reason != ""
	if disabled {
		gtx = gtx.Disabled()
	}
	return chrome.Clickable(gtx, b.click, ps.palette.Text, chrome.Dp(gtx, theme.RadiusDecision), func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{Role: platform.RoleButton, Name: b.label, Description: b.key.about, Reason: b.reason, Disabled: disabled, Action: "activate"}
		hovered := !disabled && b.click.Hovered()
		lk := chrome.ResolveButtonLook(kindOf(b.variant), disabled, hovered, ps.palette, ps.point)
		dims := b.face(gtx, ps, lk, disabled)
		bounds := image.Rectangle{Max: dims.Size}
		if disabled {
			defer clip.Rect(bounds).Push(gtx.Ops).Pop()
		}
		n.Add(gtx.Ops)
		access.Add(gtx, bounds, n, access.Actions{Click: b.click})
		return dims
	})
}

func (b button) face(gtx layout.Context, ps paints, lk chrome.ButtonLook, disabled bool) layout.Dimensions {
	pad, gap := chrome.Dp(gtx, inlinePad(b.variant)), chrome.Dp(gtx, theme.Space2)
	inner := sized(gtx)
	keyMacro, keyDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return b.keyGlyph(gtx, ps, lk) })
	keySpan := 0
	if keyDims.Size.X > 0 {
		keySpan = keyDims.Size.X + gap
	}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*pad-keySpan)
	labelMacro, labelDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return b.labelGlyph(gtx, ps, lk) })
	size := b.extent(gtx, labelDims.Size.X+2*pad+keySpan, labelDims.Size.Y)
	labelAt := image.Pt(pad, (size.Y-labelDims.Size.Y)/2)
	keyAt := image.Pt(size.X-pad-keyDims.Size.X, (size.Y-keyDims.Size.Y)/2)
	if b.variant == variantQuiet {
		labelAt.X = (size.X - labelDims.Size.X - keySpan) / 2
		keyAt.X = labelAt.X + labelDims.Size.X + gap
	}
	chrome.PaintButtonBox(gtx, chrome.ButtonBox{
		Click: b.click, Look: lk,
		Size: size, Radius: chrome.Dp(gtx, theme.RadiusDecision), Disabled: disabled, Still: ps.still,
	}, func(gtx layout.Context) {
		if b.variant == variantQuiet {
			underline(gtx, lk.Ink, labelAt, labelDims)
		}
		chrome.Place(gtx, labelAt, labelMacro)
		chrome.Place(gtx, keyAt, keyMacro)
	})
	return layout.Dimensions{Size: size}
}

func (b button) labelGlyph(gtx layout.Context, ps paints, lk chrome.ButtonLook) layout.Dimensions {
	lines := 1
	if b.wrap {
		lines = 0
	}
	return chrome.PaintText(gtx, ps.shaper, chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: b.size,
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: lk.Ink, MaxLines: lines,
	}, b.label)
}

func (b button) keyGlyph(gtx layout.Context, ps paints, lk chrome.ButtonLook) layout.Dimensions {
	if b.key.glyph == "" {
		return layout.Dimensions{}
	}
	return chrome.InlineKeycap(gtx, ps.shaper, lk.Ink, b.key.glyph)
}

func (b button) extent(gtx layout.Context, width, height int) image.Point {
	size := image.Pt(width, max(chrome.Dp(gtx, b.height), height))
	if b.stretch {
		size.X = gtx.Constraints.Max.X
	}
	size.X = max(size.X, gtx.Constraints.Min.X)
	return size
}

func underline(gtx layout.Context, c color.NRGBA, at image.Point, dims layout.Dimensions) {
	y := at.Y + dims.Size.Y - dims.Baseline + chrome.Dp(gtx, theme.Space1)
	chrome.FillRect(gtx, c, image.Rect(at.X, y, at.X+dims.Size.X, y+chrome.Dp(gtx, theme.BorderWidth)))
}

func (b button) natural(gtx layout.Context, ps paints) int {
	lk := chrome.ResolveButtonLook(kindOf(b.variant), false, false, ps.palette, ps.point)
	free := sized(gtx)
	free.Constraints.Max.X = 1 << 20
	_, labelDims := chrome.Record(free, func(gtx layout.Context) layout.Dimensions { return b.labelGlyph(gtx, ps, lk) })
	_, keyDims := chrome.Record(free, func(gtx layout.Context) layout.Dimensions { return b.keyGlyph(gtx, ps, lk) })
	width := labelDims.Size.X + 2*chrome.Dp(gtx, inlinePad(b.variant))
	if keyDims.Size.X > 0 {
		width += keyDims.Size.X + chrome.Dp(gtx, theme.Space2)
	}
	return width
}

func decision(click *widget.Clickable, name string, keys shortcut, v variant) button {
	b := button{click: click, label: name, key: keys, variant: v, height: theme.DecisionHeight, size: theme.SizeSmall}
	switch v {
	case variantPoint:
		b.height, b.size = theme.PrimaryDecisionHeight, theme.SizeBody
	case variantQuiet:
		b.height = theme.ControlHeight
	case variantDecision, variantDestructive, variantSecondary:
	}
	return b
}
