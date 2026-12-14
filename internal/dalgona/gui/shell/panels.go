//go:build gui

package shell

import (
	"cmp"
	"image"
	"slices"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const closeLabel = "Close"

type panelHost struct {
	route      Route
	panel      Panel
	opener     event.Tag
	open       bool
	scrim      int
	scrimClick gesture.Click
	cardGuard  int
	enter      chrome.EnterMotion
	bodyBar    chrome.Scrollbar
	done       widget.Clickable
	folder     widget.Selectable
}

func (h *panelHost) active() bool { return h.open }

func (h *panelHost) showing(name string) bool { return h.open && h.route.Panel == name }

func (h *panelHost) showingBuiltin() bool {
	return h.showing(statusRoute) || h.showing(sandboxRoute)
}

func (s *Shell) OpenPanel(r Route) {
	s.openPanel(r, nil)
}

func (s *Shell) openPanel(r Route, opener event.Tag) {
	if isDrawerRoute(r.Panel) {
		s.openDrawerRoute(r, opener)
		return
	}
	if r.Panel == statusRoute || r.Panel == sandboxRoute {
		s.menu.open, s.apps.open, s.palette.open, s.band.folderOpen = false, false, false, false
		s.focus.cancelRestore()
		s.panel = panelHost{route: r, opener: opener, open: true, folder: s.panel.folder}
		s.panel.enter.Trigger()
		s.focus.request(&s.panel.done)
		return
	}
	p, ok := s.parts.Panels[r.Panel]
	if !ok {
		s.notices.local("The "+r.Panel+" panel is not part of this build; update dalgona to use it", state.NoticeError)
		return
	}
	s.menu.open, s.apps.open, s.palette.open, s.band.folderOpen = false, false, false, false
	s.focus.cancelRestore()
	s.panel = panelHost{route: r, panel: p, opener: opener, open: true, folder: s.panel.folder}
	p.Opened(r)
}

func (s *Shell) closeModalPanel() {
	if !s.panel.open {
		return
	}
	s.focus.restore(s.panel.opener)
	s.panel.open, s.panel.panel = false, nil
}

func (s *Shell) closePanel() {
	if s.panel.open {
		s.closeModalPanel()
		return
	}
	s.closeDrawerImmediate()
}

func (s *Shell) restoreTarget() event.Tag {
	switch {
	case s.open.Thread == "":
		return &s.start
	case s.parts.Composer != nil && s.composerUsable:
		return s.parts.Composer.FocusTag()
	case s.parts.Transcript != nil:
		return s.parts.Transcript.FocusTag()
	}
	return nil
}

func (s *Shell) updateStatusPanel(gtx layout.Context, escape bool) {
	if !s.panel.showingBuiltin() {
		return
	}
	scrimClicked := false
	for {
		ev, ok := s.panel.scrimClick.Update(gtx.Source)
		if !ok {
			break
		}
		if ev.Kind == gesture.KindClick {
			scrimClicked = true
		}
	}
	if s.panel.done.Clicked(gtx) || escape || scrimClicked {
		s.closePanel()
	}
}

func (s *Shell) overlay(gtx layout.Context, f frame) {
	if !s.modal() {
		return
	}
	s.block(gtx)
	switch {
	case s.close.asking():
		s.card(gtx, f, s.closeSpec(f))
	case s.switching.asking():
		s.card(gtx, f, s.switchSpec(f))
	case s.palette.open:
		defer paint.PushOpacity(gtx.Ops, s.palette.enter.Opacity(gtx, f.still)).Pop()
		s.layoutPalette(gtx, f)
	case s.panel.showingBuiltin():
		defer paint.PushOpacity(gtx.Ops, s.panel.enter.Opacity(gtx, f.still)).Pop()
		s.builtinCard(gtx, f)
	case s.panel.open:
		r := s.panel.route
		path := access.Path("panel", r.Panel, string(r.Thread.Endpoint), string(r.Thread.Thread), r.Turn)
		env := f.env
		env.Close = s.closeModalPanel
		access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions { return s.panel.panel.Layout(gtx, env) })
	case s.drawerModal():
		r := s.drawer.route
		path := access.Path("panel", r.Panel, string(r.Thread.Endpoint), string(r.Thread.Thread), r.Turn)
		access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions {
			return s.drawer.panel.Layout(gtx, s.drawerEnv(f.env, false))
		})
	}
}

func (s *Shell) builtinCard(gtx layout.Context, f frame) {
	if s.panel.route.Panel == statusRoute {
		s.card(gtx, f, s.statusSpec(f))
		return
	}
	s.card(gtx, f, s.sandboxSpec(f))
}

func (s *Shell) block(gtx layout.Context) {
	tag := &s.panel.scrim
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}, ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}}); !ok {
			break
		}
	}
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}

func (s *Shell) statusSpec(f frame) cardSpec {
	lines := []string{"No thread is open."}
	cwd := ""
	if f.open != nil {
		values := statusValues(f.view, f.open, s.queued(s.open))
		lines, cwd = values.details(), values.cwd
	}
	var field event.Tag
	if cwd != "" {
		field = &s.panel.folder
	}
	return cardSpec{
		title:           "Status",
		lines:           lines,
		extra:           s.folderField(f, cwd),
		field:           field,
		backdropDismiss: true,
		buttons:         []button{{click: &s.panel.done, label: closeLabel, variant: pointed, hue: f.theme.Point(s.open.Thread)}},
	}
}

func (s *Shell) sandboxSpec(f frame) cardSpec {
	ep, hasEp := endpointOf(f.view, s.open.Endpoint)
	if eps := f.view.Endpoints(); !hasEp && len(eps) > 0 {
		ep = eps[0]
	}
	sb := ep.Capabilities.Sandbox
	effective, requested := "unknown", ep.DraftSandbox
	if f.open != nil {
		requested = f.open.Sandbox
		if f.open.EffectiveSandbox != "" {
			effective = normalizeSandboxMode(f.open.EffectiveSandbox)
		}
	} else if sb != nil && !sb.Available {
		effective = "off"
	}
	lines := make([]string, 1, 4)
	lines[0] = "sandbox mode: " + effective
	if mode := cmp.Or(requested, ep.Config.SandboxMode); mode != "" {
		lines = append(lines, "requested mode: "+normalizeSandboxMode(mode))
	}
	backend, outer := sandboxCapabilitiesSummary(sb, f.open != nil && f.open.OuterSandbox)
	return cardSpec{
		title:           "Sandbox",
		lines:           append(lines, "backend: "+backend, "outer sandbox: "+outer),
		backdropDismiss: true,
		buttons:         []button{{click: &s.panel.done, label: closeLabel, variant: pointed, hue: f.theme.Point(s.open.Thread)}},
	}
}

func sandboxCapabilitiesSummary(sb *rpc.SandboxCapabilities, threadOuter bool) (backend, outer string) {
	outer = "no"
	if threadOuter {
		outer = "yes"
	}
	if sb == nil {
		return "unknown", outer
	}
	backend = cmp.Or(sb.Backend, "unknown")
	switch {
	case sb.Available:
		backend += " (available)"
	case sb.UnavailableCause != "":
		backend += " (unavailable: " + sb.UnavailableCause + ")"
	default:
		backend += " (unavailable)"
	}
	if sb.OuterSandbox {
		outer = "yes"
		if sb.OuterSandboxReason != "" {
			outer += " (" + sb.OuterSandboxReason + ")"
		}
	}
	return backend, outer
}

func (s *Shell) folderField(f frame, cwd string) layout.Widget {
	if cwd == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		if s.panel.folder.Text() != cwd {
			s.panel.folder.SetText(cwd)
		}
		return labelled(gtx, "Working directory "+cwd, func(gtx layout.Context) layout.Dimensions {
			return s.panel.folder.Layout(gtx, s.shaper, font(platform.CodeFace, theme.WeightText), unit.Sp(theme.SizeSmall), chrome.Material(gtx, p.Text), chrome.Material(gtx, p.Tone))
		})
	}
}

type cardSpec struct {
	title           string
	lines           []string
	extra           layout.Widget
	field           event.Tag
	backdropDismiss bool
	buttons         []button
}

func (c cardSpec) ring() []event.Tag {
	var ring []event.Tag
	if c.field != nil {
		ring = append(ring, c.field)
	}
	for _, b := range c.buttons {
		ring = append(ring, b.click)
	}
	return ring
}

func traverse(gtx layout.Context, ring []event.Tag) {
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			return
		}
		press, isKey := e.(key.Event)
		if !isKey || press.State != key.Press || len(ring) == 0 {
			continue
		}
		at, step := slices.IndexFunc(ring, gtx.Focused), 1
		if press.Modifiers.Contain(key.ModShift) {
			at, step = max(at, 0), -1
		}
		gtx.Execute(key.FocusCmd{Tag: ring[(at+step+len(ring))%len(ring)]})
	}
}

func (s *Shell) card(gtx layout.Context, f frame, spec cardSpec) {
	traverse(gtx, spec.ring())
	p := f.palette
	size := gtx.Constraints.Max
	scrim := image.Rectangle{Max: size}
	chrome.Scrim(gtx, f.theme, f.opaque, scrim)
	if spec.backdropDismiss {
		scrimStack := clip.Rect(scrim).Push(gtx.Ops)
		s.panel.scrimClick.Add(gtx.Ops)
		scrimStack.Pop()
	}
	clearance := min(chrome.Dp(gtx, theme.Space8), size.X/8, size.Y/8)
	width := min(chrome.Dp(gtx, theme.StatusCompactWidth), size.X-2*clearance)
	pad := chrome.Dp(gtx, theme.Space5)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, width-2*pad), 0),
		Max: image.Pt(max(0, width-2*pad), max(0, size.Y-2*clearance-2*pad)),
	}
	title, titleDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.cardHeader(gtx, p, spec.title)
	})
	footer, footerDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return s.cardButtons(gtx, p, spec.buttons) })
	gap := chrome.Dp(gtx, theme.Space4)
	bodyGtx := inner
	bodyGtx.Constraints.Max.Y = max(0, inner.Constraints.Max.Y-titleDims.Size.Y-footerDims.Size.Y-2*gap)
	body, bodyDims := chrome.Record(bodyGtx, func(gtx layout.Context) layout.Dimensions { return s.cardBody(gtx, p, spec) })
	height := 2*pad + titleDims.Size.Y + bodyDims.Size.Y + footerDims.Size.Y + 2*gap
	origin := image.Pt((size.X-width)/2, max(clearance, (size.Y-height)/2))
	defer op.Offset(origin).Push(gtx.Ops).Pop()
	frameRect := image.Rect(0, 0, width, height)
	drainPointerGuard(gtx, &s.panel.cardGuard, frameRect)
	scale := s.panel.enter.Scale(gtx, f.still)
	chrome.ScaleAround(gtx, frameRect.Size(), scale, func() {
		chrome.PaintCard(gtx, f.theme, frameRect, chrome.Dp(gtx, theme.RadiusCard))
		chrome.Place(gtx, image.Pt(pad, pad), title)
		chrome.Place(gtx, image.Pt(pad, pad+titleDims.Size.Y+gap), body)
		chrome.Place(gtx, image.Pt(pad, pad+titleDims.Size.Y+gap+bodyDims.Size.Y+gap), footer)
	})
}

func (s *Shell) cardHeader(gtx layout.Context, p theme.Palette, title string) layout.Dimensions {
	st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading, Leading: theme.LeadingQuestion, Tracking: theme.TrackingTitle, Color: p.Text}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return labelled(gtx, title, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.shaper, st, title)
			})
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space3)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.Keycap(gtx, s.shaper, p, "Esc")
		}),
	)
}

func (s *Shell) cardBody(gtx layout.Context, p theme.Palette, spec cardSpec) layout.Dimensions {
	prose := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
	count := len(spec.lines)
	if spec.extra != nil {
		count++
	}
	return s.panel.bodyBar.LayoutList(gtx, p, &s.panelBody, count, func(gtx layout.Context, i int) layout.Dimensions {
		return layout.Inset{Bottom: logical(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if i == len(spec.lines) {
				return spec.extra(gtx)
			}
			return chrome.DrawText(gtx, s.shaper, prose, spec.lines[i])
		})
	})
}

func (s *Shell) cardButtons(gtx layout.Context, p theme.Palette, buttons []button) layout.Dimensions {
	gap := chrome.Dp(gtx, theme.Space3)
	room := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	calls := make([]op.CallOp, len(buttons))
	sizes := make([]image.Point, len(buttons))
	total, tallest := 0, 0
	for i, b := range buttons {
		call, dims := chrome.Record(child, func(gtx layout.Context) layout.Dimensions { return s.control(gtx, p, b) })
		calls[i], sizes[i] = call, dims.Size
		total += dims.Size.X
		tallest = max(tallest, dims.Size.Y)
	}
	total += gap * max(0, len(buttons)-1)
	if total <= room {
		x := room - total
		for i := range calls {
			chrome.Place(gtx, image.Pt(x, 0), calls[i])
			x += sizes[i].X + gap
		}
		return layout.Dimensions{Size: image.Pt(room, tallest)}
	}
	y := 0
	for i := len(calls) - 1; i >= 0; i-- {
		chrome.Place(gtx, image.Pt(0, y), calls[i])
		y += sizes[i].Y + gap
	}
	return layout.Dimensions{Size: image.Pt(room, max(0, y-gap))}
}
