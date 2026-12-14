//go:build gui

package panel

import (
	"image"
	"slices"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	compactSpan  = theme.Dp(256)
	clearanceCut = 4
)

var wideModalTitles = map[string]bool{
	"Changes":                true,
	"Files":                  true,
	"Terminal":               true,
	"Diagnostics":            true,
	"Failures and reporting": true,
	"Review changes":         true,
	"Endpoints":              true,
	"MCP servers":            true,
	"Runner":                 true,
	"Archived threads":       true,
	"Open an earlier thread": true,
	"Usage":                  true,
	"Callers":                true,
	"Agents":                 true,
	"Side question":          true,
	"Report a bug":           true,
	"Handoff":                true,
	"Keywords":               true,
}

var backdropBlockedTitles = map[string]bool{
	"Log in":   true,
	"Terminal": true,
}

type Frame struct {
	body           layout.List
	bar            chrome.Scrollbar
	enter          chrome.EnterMotion
	scrim          gesture.Click
	cardGuard      int
	dismiss        Button
	ring           []event.Tag
	focused        event.Tag
	settle         bool
	dismissPending bool
}

type Content struct {
	Title     string
	Context   string
	Rows      int
	Row       layout.ListElement
	Actions   []layout.Widget
	Dismiss   string
	OnDismiss func()
	Wide      bool
}

func (f *Frame) Reset() {
	f.body = layout.List{Axis: layout.Vertical}
	f.bar = chrome.Scrollbar{}
	f.enter.Trigger()
	f.scrim = gesture.Click{}
	f.dismiss = Button{}
	f.focused = nil
	f.settle = true
	f.dismissPending = false
}

func (f *Frame) RequestDismiss() {
	if f != nil {
		f.dismissPending = true
	}
}

func (f *Frame) Focusable(tag event.Tag) {
	f.ring = append(f.ring, tag)
}

func (f *Frame) hasFocus(gtx layout.Context) bool {
	return slices.IndexFunc(f.ring, gtx.Focused) >= 0
}

func (f *Frame) Layout(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	if env.Docked {
		return f.layoutDocked(gtx, env, c)
	}
	f.body.Axis = layout.Vertical
	f.traverse(gtx)
	f.ring = f.ring[:0]
	wantDismiss := f.consumeDismiss(gtx, c)
	size := gtx.Constraints.Max
	f.paintScrim(gtx, env, size)
	access.Group(gtx, platform.SemanticNode{ID: "panel", Role: platform.RoleDialog, Name: c.Title}, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		f.card(gtx, env, c)
		return layout.Dimensions{Size: size}
	})
	if f.dismissPending {
		f.dismissPending = false
		wantDismiss = true
	}
	if f.escapePressed(gtx) {
		wantDismiss = true
	}
	if wantDismiss {
		dismiss(env, c)
		gtx.Execute(op.InvalidateCmd{})
	}
	f.restore(gtx)
	return layout.Dimensions{Size: size}
}

func (f *Frame) layoutDocked(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	f.body.Axis = layout.Vertical
	if !env.Modal && f.hasFocus(gtx) {
		f.traverse(gtx)
	}
	f.ring = f.ring[:0]
	wantDismiss := !env.Modal && f.consumeDockedDismiss(gtx)
	size := gtx.Constraints.Max
	f.dockedCard(gtx, env, c)
	if !env.Modal {
		if f.dismissPending {
			f.dismissPending = false
			wantDismiss = true
		}
		if f.escapePressed(gtx) {
			wantDismiss = true
		}
		if wantDismiss {
			dismiss(env, c)
			gtx.Execute(op.InvalidateCmd{})
		}
		f.restoreDocked(gtx)
	}
	return layout.Dimensions{Size: size}
}

func (f *Frame) consumeDockedDismiss(gtx layout.Context) bool {
	want := f.dismissPending
	f.dismissPending = false
	if f.dismiss.Clicked(gtx) {
		want = true
	}
	return want
}

func (f *Frame) dockedCard(gtx layout.Context, env shell.Env, c Content) {
	p := env.Theme.Palette()
	size := gtx.Constraints.Max
	chrome.FillRect(gtx, p.Surface, image.Rectangle{Max: size})
	padX := chrome.Dp(gtx, theme.Space3)
	padY := chrome.Dp(gtx, theme.Space3)
	ctxPadY := chrome.Dp(gtx, theme.Space2)
	border := chrome.Dp(gtx, theme.BorderWidth)
	innerWidth := max(0, size.X-2*padX)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(innerWidth, size.Y)}
	var ctxCall op.CallOp
	var ctxSize image.Point
	ctxBlockH := 0
	if c.Context != "" {
		ctxCall, ctxSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, noteText(p), c.Context)
		})
		ctxBlockH = ctxSize.Y + 2*ctxPadY + border
	}
	hasFooter := len(c.Actions) > 0 || c.Dismiss != ""
	var footCall op.CallOp
	var footSize image.Point
	footBlockH := 0
	start := len(f.ring)
	if hasFooter {
		footCall, footSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions {
			return f.dockedFooter(gtx, env, c)
		})
		footBlockH = footSize.Y + 2*padY + border
	}
	split := len(f.ring)
	room := max(0, size.Y-ctxBlockH-footBlockH-2*padY)
	bodyCall, _ := f.layoutBody(inner, p, c, room)
	f.footerLast(start, split)
	y := 0
	if c.Context != "" {
		chrome.Place(gtx, image.Pt(padX, ctxPadY), ctxCall)
		y = ctxSize.Y + 2*ctxPadY
		chrome.FillRect(gtx, p.Line, image.Rect(0, y, size.X, y+border))
		y += border
	}
	chrome.Place(gtx, image.Pt(padX, y+padY), bodyCall)
	if hasFooter {
		fy := max(y+padY, size.Y-footBlockH)
		chrome.FillRect(gtx, p.Line, image.Rect(0, fy, size.X, fy+border))
		chrome.Place(gtx, image.Pt(padX+max(0, innerWidth-footSize.X), fy+border+padY), footCall)
	}
}

func (f *Frame) dockedFooter(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	widgets := slices.Clone(c.Actions)
	if c.Dismiss != "" {
		widgets = append(widgets, func(gtx layout.Context) layout.Dimensions {
			return f.dismiss.Layout(gtx, f, env, c.Dismiss, Quiet)
		})
	}
	return flow(gtx, widgets)
}

func (f *Frame) restoreDocked(gtx layout.Context) {
	f.settle = false
	if len(f.ring) == 0 {
		return
	}
	if f.focused != nil && !slices.Contains(f.ring, f.focused) && gtx.Focused(f.focused) {
		gtx.Execute(key.FocusCmd{Tag: f.ring[0]})
		f.focused = f.ring[0]
		return
	}
	if at := slices.IndexFunc(f.ring, gtx.Focused); at >= 0 {
		f.focused = f.ring[at]
	}
}

func (f *Frame) consumeDismiss(gtx layout.Context, c Content) bool {
	want := f.dismissPending
	f.dismissPending = false
	if f.dismiss.Clicked(gtx) {
		want = true
	}
	if f.scrimClicked(gtx) && allowsBackdropDismiss(c) {
		want = true
	}
	return want
}

func (f *Frame) scrimClicked(gtx layout.Context) bool {
	clicked := false
	for {
		ev, ok := f.scrim.Update(gtx.Source)
		if !ok {
			return clicked
		}
		if ev.Kind == gesture.KindClick {
			clicked = true
		}
	}
}

func (f *Frame) paintScrim(gtx layout.Context, env shell.Env, size image.Point) {
	bounds := image.Rectangle{Max: size}
	chrome.Scrim(gtx, env.Theme, env.Opaque, bounds)
	stack := clip.Rect(bounds).Push(gtx.Ops)
	f.scrim.Add(gtx.Ops)
	stack.Pop()
}

func allowsBackdropDismiss(c Content) bool {
	if backdropBlockedTitles[c.Title] {
		return false
	}
	return c.Dismiss == "" || c.Dismiss == "Close" || c.Title == "Choose a model"
}

func modalMaxWidth(c Content) theme.Dp {
	if c.Wide || wideModalTitles[c.Title] {
		return theme.ModalMaxWidth
	}
	return theme.StatusCompactWidth
}

func dismiss(env shell.Env, c Content) {
	if c.OnDismiss != nil {
		c.OnDismiss()
		return
	}
	env.Close()
}

func clearance(gtx layout.Context, size image.Point) int {
	spare := (min(size.X, size.Y) - chrome.Dp(gtx, compactSpan)) / clearanceCut
	return min(max(spare, chrome.Dp(gtx, theme.Space2)), chrome.Dp(gtx, theme.Space8))
}

type cardParts struct {
	title, body, footer           op.CallOp
	titleSize, bodySize, footSize image.Point
}

func (f *Frame) card(gtx layout.Context, env shell.Env, c Content) {
	p := env.Theme.Palette()
	size := gtx.Constraints.Max
	margin := clearance(gtx, size)
	pad := chrome.Dp(gtx, theme.Space4)
	spacing := chrome.Dp(gtx, theme.Space3)
	if size.Y < gtx.Sp(unit.Sp(compactSpan)) {
		margin = chrome.Dp(gtx, theme.Space1)
		pad, spacing = margin, margin
	}
	border := chrome.Dp(gtx, theme.BorderWidth)
	width := min(chrome.Dp(gtx, modalMaxWidth(c)), size.X-2*margin)
	innerWidth := max(0, width-2*pad)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(innerWidth, size.Y)}
	var parts cardParts
	start := len(f.ring)
	parts.footer, parts.footSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions { return f.footer(gtx, env, c) })
	split := len(f.ring)
	room := size.Y - 2*margin - 2*pad - parts.footSize.Y - 2*spacing - 2*border
	parts.title, parts.titleSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions {
		return f.header(gtx, env, c, 0)
	})
	if room-parts.titleSize.Y < 2*chrome.Dp(gtx, theme.ControlHeight) {
		parts.title, parts.titleSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions {
			return f.header(gtx, env, c, 1)
		})
	}
	parts.body, parts.bodySize = f.layoutBody(inner, p, c, room-parts.titleSize.Y)
	f.footerLast(start, split)
	height := 2*pad + parts.titleSize.Y + parts.bodySize.Y + parts.footSize.Y + 2*spacing + 2*border
	origin := image.Pt((size.X-width)/2, max(0, (size.Y-height)/2))
	defer op.Offset(origin).Push(gtx.Ops).Pop()
	box := image.Rectangle{Max: image.Pt(width, height)}
	f.drainCardGuard(gtx, box)
	scale := f.enter.Scale(gtx, env.Still)
	chrome.ScaleAround(gtx, box.Size(), scale, func() {
		chrome.PaintCard(gtx, env.Theme, box, chrome.Dp(gtx, theme.RadiusCard))
		f.placeCardParts(gtx, p, parts, cardMetrics{pad: pad, innerWidth: innerWidth, spacing: spacing, border: border})
	})
}

type cardMetrics struct {
	pad, innerWidth, spacing, border int
}

func (f *Frame) placeCardParts(gtx layout.Context, p theme.Palette, parts cardParts, m cardMetrics) {
	half, rest := m.spacing/2, m.spacing-m.spacing/2
	y := m.pad
	chrome.Place(gtx, image.Pt(m.pad, y), parts.title)
	y += parts.titleSize.Y + half
	chrome.FillRect(gtx, p.Line, image.Rect(m.pad, y, m.pad+m.innerWidth, y+m.border))
	y += m.border + rest
	chrome.Place(gtx, image.Pt(m.pad, y), parts.body)
	y += parts.bodySize.Y + half
	chrome.FillRect(gtx, p.Line, image.Rect(m.pad, y, m.pad+m.innerWidth, y+m.border))
	y += m.border + rest
	chrome.Place(gtx, image.Pt(m.pad+max(0, m.innerWidth-parts.footSize.X), y), parts.footer)
}

func (f *Frame) drainCardGuard(gtx layout.Context, box image.Rectangle) {
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &f.cardGuard, Kinds: pointer.Press | pointer.Release}); !ok {
			break
		}
	}
	stack := clip.Rect(box).Push(gtx.Ops)
	event.Op(gtx.Ops, &f.cardGuard)
	stack.Pop()
}

func (f *Frame) header(gtx layout.Context, env shell.Env, c Content, maxLines int) layout.Dimensions {
	p := env.Theme.Palette()
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return f.headerText(gtx, env, p, c, maxLines)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: dpUnit(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.Keycap(gtx, env.Shaper, p, "Esc")
			})
		}),
	)
}

func (f *Frame) headerText(gtx layout.Context, env shell.Env, p theme.Palette, c Content, maxLines int) layout.Dimensions {
	title, note := titleText(p), noteText(p)
	title.MaxLines, note.MaxLines = maxLines, maxLines
	if c.Context == "" {
		return chrome.DrawText(gtx, env.Shaper, title, c.Title)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, title, c.Title)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: dpUnit(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, env.Shaper, note, c.Context)
			})
		}),
	)
}

func recordSize(gtx layout.Context, w layout.Widget) (op.CallOp, image.Point) {
	call, dims := chrome.Record(gtx, w)
	return call, dims.Size
}

func (f *Frame) layoutBody(gtx layout.Context, p theme.Palette, c Content, room int) (op.CallOp, image.Point) {
	gtx.Constraints = layout.Constraints{Min: image.Pt(gtx.Constraints.Max.X, 0), Max: image.Pt(gtx.Constraints.Max.X, max(0, room))}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return f.bar.LayoutList(gtx, p, &f.body, c.Rows, func(gtx layout.Context, i int) layout.Dimensions {
			return access.Scrollable(gtx, &f.body, i, func(gtx layout.Context) layout.Dimensions {
				if i == 0 {
					return c.Row(gtx, i)
				}
				return layout.Inset{Top: dpUnit(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return c.Row(gtx, i) })
			})
		})
	})
	return call, dims.Size
}

func (f *Frame) footerLast(start, split int) {
	slices.Reverse(f.ring[start:split])
	slices.Reverse(f.ring[split:])
	slices.Reverse(f.ring[start:])
}

func (f *Frame) footer(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	label := c.Dismiss
	if label == "" {
		label = "Close"
	}
	widgets := append(slices.Clip(c.Actions), func(gtx layout.Context) layout.Dimensions {
		return f.dismiss.Layout(gtx, f, env, label, Quiet)
	})
	return flow(gtx, widgets)
}

func flow(gtx layout.Context, widgets []layout.Widget) layout.Dimensions {
	spacing := chrome.Dp(gtx, theme.Space3)
	limit := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	type piece struct {
		call op.CallOp
		at   image.Point
	}
	pieces := make([]piece, 0, len(widgets))
	var x, y, line, width int
	for _, w := range widgets {
		call, dims := chrome.Record(child, w)
		if x > 0 && x+dims.Size.X > limit {
			x, y, line = 0, y+line+spacing, 0
		}
		pieces = append(pieces, piece{call: call, at: image.Pt(x, y)})
		x += dims.Size.X + spacing
		line = max(line, dims.Size.Y)
		width = max(width, x-spacing)
	}
	for _, pc := range pieces {
		chrome.Place(gtx, pc.at, pc.call)
	}
	return layout.Dimensions{Size: image.Pt(width, y+line)}
}

func (f *Frame) traverse(gtx layout.Context) {
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			return
		}
		press, isKey := e.(key.Event)
		if !isKey || press.State != key.Press {
			continue
		}
		step := 1
		if press.Modifiers.Contain(key.ModShift) {
			step = -1
		}
		f.Step(gtx, step)
	}
}

func (f *Frame) Step(gtx layout.Context, step int) {
	if len(f.ring) > 0 {
		gtx.Execute(key.FocusCmd{Tag: f.ring[f.next(gtx, step)]})
	}
}

func (f *Frame) next(gtx layout.Context, step int) int {
	at := slices.IndexFunc(f.ring, gtx.Focused)
	if at < 0 {
		if step > 0 {
			return 0
		}
		return len(f.ring) - 1
	}
	return (at + step + len(f.ring)) % len(f.ring)
}

func (f *Frame) escapePressed(gtx layout.Context) bool {
	pressed := false
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if press, isKey := e.(key.Event); isKey && press.State == key.Press {
			pressed = true
		}
	}
}

func (f *Frame) restore(gtx layout.Context) {
	if len(f.ring) == 0 {
		return
	}
	lost := f.focused != nil && !slices.Contains(f.ring, f.focused)
	if f.settle || lost {
		f.settle = false
		gtx.Execute(key.FocusCmd{Tag: f.ring[0]})
		f.focused = f.ring[0]
		return
	}
	if at := slices.IndexFunc(f.ring, gtx.Focused); at >= 0 {
		f.focused = f.ring[at]
	}
}
