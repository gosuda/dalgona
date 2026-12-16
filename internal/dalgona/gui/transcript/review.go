//go:build gui

package transcript

import (
	"context"
	"image"
	"slices"
	"sync"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type job struct {
	cancel context.CancelFunc
	name   string
	gen    uint64
}

type reviewer struct {
	t         *Transcript
	opened    bool
	opener    event.Tag
	mount     *reviewMount
	thread    state.ThreadKey
	link      any
	fields    []*viewField
	pane      *pane
	focus     struct{ _ byte }
	bridge    bridge
	close     widget.Clickable
	copyAll   widget.Clickable
	export    widget.Clickable
	search    widget.Clickable
	find      *editor.Editor
	findInput *platform.EditorInput
	tags      []event.Tag
	lastFocus event.Tag
	refocus   bool
	mu        sync.Mutex
	jobs      []*job
	gen       uint64
	status    string
	copied    *reviewCopy
	spill     *pane
	copyErr   error
	match     *matchSpot
}

type reviewMount struct {
	target   *row
	revision string
	frame    uint64
}

type matchSpot struct {
	field  int
	offset uint64
	length int
}

func (t *Transcript) newReviewer() *reviewer {
	return &reviewer{t: t, bridge: bridge{wake: t.deps.Wake}}
}

func (r *reviewer) active() bool { return r != nil && r.opened }

func (r *reviewer) busy() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs) > 0 || r.copied != nil || r.copyErr != nil || r.bridge.waiting()
}

func (t *Transcript) openReview(gtx layout.Context, target *row, opener event.Tag) {
	if target.entry.privateAsk() {
		return
	}
	source := platform.NewEditorInput()
	find, err := editor.New(textinput.Policy{
		Lines: textinput.SingleLine,
		Limit: textinput.Limit{Unit: textinput.Bytes, Max: document.PageBytes},
	}, textinput.Draft{}, source)
	if err != nil {
		t.notice = "Full text could not open: " + err.Error()
		return
	}
	if t.review == nil {
		t.review = t.newReviewer()
	}
	r := t.review
	r.cancelJobs()
	if r.spill != nil {
		t.pendingCopy = nil
	}
	r.mu.Lock()
	r.match, r.status = nil, ""
	r.mu.Unlock()
	r.opened, r.opener, r.thread = true, opener, target.entry.Thread
	r.spill = nil
	r.find, r.findInput = find, source
	r.refocus, r.lastFocus = false, nil
	r.pane = newPane(target.entry.Thread)
	r.pane.pinTop = true
	r.fields = t.viewFields(target.entry)
	r.mountReview(gtx, target)
}

func (r *reviewer) mountReview(gtx layout.Context, target *row) {
	r.link = nil
	if v := r.t.env.View; v != nil {
		if tv, ok := v.Thread(r.thread); ok {
			r.link = tv.Link
		}
	}
	r.mount = nil
	if p := r.t.panes[r.thread]; p != nil && r.opener == &target.open {
		r.mount = &reviewMount{target: target, revision: target.entry.Item.Header.ItemRevision, frame: p.frame}
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	gtx.Execute(key.FocusCmd{Tag: &r.focus})
}

func (r *reviewer) shut(gtx layout.Context) {
	r.cancelJobs()
	if pending := r.t.pendingCopy; pending != nil && pending.pane == r.pane {
		r.t.pendingCopy = nil
	}
	r.opened, r.refocus, r.lastFocus = false, true, nil
	r.mount = nil
	r.fields, r.pane = nil, nil
	r.find, r.findInput = nil, nil
	clear(r.tags)
	r.tags = r.tags[:0]
	gtx.Execute(key.FocusCmd{Tag: r.opener})
	gtx.Execute(op.InvalidateCmd{})
}

func (r *reviewer) cancelJobs() {
	r.mu.Lock()
	r.gen++
	for _, j := range r.jobs {
		j.cancel()
	}
	r.jobs = nil
	r.copyErr = nil
	if r.copied != nil {
		_ = r.copied.Close()
		r.copied = nil
	}
	r.mu.Unlock()
	r.bridge.abort()
}

func (r *reviewer) restoreFocus(gtx layout.Context, p *pane) {
	if r == nil || !r.refocus || !gtx.Enabled() {
		return
	}
	tag := r.t.FocusTag()
	if p != nil && p.key == r.thread {
		for _, placed := range p.placed {
			if placed.last && &placed.row.open == r.opener {
				tag = r.opener
				break
			}
		}
	}
	r.refocus, r.opener = false, nil
	gtx.Execute(key.FocusCmd{Tag: tag})
}

func (t *Transcript) layoutReview(gtx layout.Context, env shell.Env, tv *state.ThreadView) {
	r := t.review
	if r == nil {
		return
	}
	if !r.active() {
		r.settleSpill(gtx, env, tv)
		r.bridge.serve(env.View, t.loader.epoch, env.Submit)
		if !env.Modal {
			r.restoreFocus(gtx, t.panes[env.Thread])
		}
		return
	}
	if !r.prepare(gtx, env, tv) {
		return
	}
	if env.Modal {
		gtx = access.Hide(gtx.Disabled())
	} else {
		r.handleKeys(gtx)
		if !r.active() {
			return
		}
		if r.close.Clicked(gtx) {
			r.shut(gtx)
			return
		}
		r.flushCopy(gtx)
	}
	r.bridge.serve(env.View, t.loader.epoch, env.Submit)
	r.step(env.View, t.loader.epoch, env.Submit)
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, t.palette.Surface, clip.Rect{Max: size}.Op())
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &r.focus)
	pointer.CursorDefault.Add(gtx.Ops)
	access.Group(gtx, platform.SemanticNode{ID: "full-text", Role: platform.RoleDialog, Name: "Full text"}, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return r.titleBar(gtx, env) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return r.findBar(gtx, env)
				})
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return r.body(gtx, env)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return r.footer(gtx, env) }),
		)
	})
	r.focusOrder(gtx)
}

func (r *reviewer) prepare(gtx layout.Context, env shell.Env, tv *state.ThreadView) bool {
	if tv == nil || r.thread != env.Thread {
		r.shut(gtx)
		return false
	}
	if r.mount != nil && !r.activateMount(gtx, r.t.panes[env.Thread], tv) {
		return false
	}
	if tv.Link != r.link {
		r.cancelJobs()
		r.link = tv.Link
		for _, f := range r.fields {
			f.reset()
		}
	}
	return true
}

func (r *reviewer) activateMount(gtx layout.Context, p *pane, tv *state.ThreadView) bool {
	m := r.mount
	if p != nil && m.frame == p.frame {
		return false
	}
	if p == nil || p.rows[m.target.id] != m.target || m.target.entry.Item.Header.ItemRevision != m.revision || tv.Link != r.link {
		r.shut(gtx)
		return false
	}
	r.mount = nil
	gtx.Execute(key.FocusCmd{Tag: &r.focus})
	return true
}

func (r *reviewer) titleBar(gtx layout.Context, env shell.Env) layout.Dimensions {
	st := caption(r.t.palette.Text)
	st.Size = theme.SizeHeading
	st.Tracking = theme.TrackingTitle
	return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: env.Theme, Edge: chrome.BarBottom, Opaque: env.Opaque}, func(gtx layout.Context) layout.Dimensions {
		inset := layout.Inset{Top: unit.Dp(theme.Space3), Bottom: unit.Dp(theme.Space3), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}
		return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, env.Shaper, st, "Full text") }),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Right: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return chrome.Keycap(gtx, env.Shaper, r.t.palette, "Esc")
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return r.t.ctrl.button(gtx, &r.close, "Close", false) }),
			)
		})
	})
}

func (r *reviewer) findBar(gtx layout.Context, env shell.Env) layout.Dimensions {
	if r.search.Clicked(gtx) && !r.running("find") {
		r.startFind()
	}
	return layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return r.editor(gtx, env) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return r.t.ctrl.button(gtx, &r.search, "Find", r.running("find"))
				})
			}),
		)
	})
}

func (r *reviewer) editor(gtx layout.Context, env shell.Env) layout.Dimensions {
	return r.t.ctrl.findEditor(gtx, r.find, "query", "Find in full text")
}

func (c control) findEditor(gtx layout.Context, ed *editor.Editor, id platform.NodeID, name string) layout.Dimensions {
	p := c.palette
	sel := p.AccentText
	sel.A = 0x48
	textMaterial := chrome.Material(gtx, p.Text)
	selectMaterial := chrome.Material(gtx, sel)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(unit.Dp(theme.Space2)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			semantic.LabelOp(name).Add(gtx.Ops)
			return ed.Layout(gtx, editor.Style{
				Shaper: c.shaper, Font: giofont.Font{Typeface: platform.ProseFace}, Size: unit.Sp(theme.SizeSmall),
				Text: textMaterial, Selection: selectMaterial,
			})
		})
	})
	radius := chrome.Dp(gtx, chrome.InnerRadiusDp(theme.RadiusCard, theme.Space2))
	bounds := image.Rectangle{Max: dims.Size}
	chrome.FillRRect(gtx, p.Canvas, bounds, radius)
	chrome.StrokeRRect(gtx, p.Strong, bounds, radius, chrome.Dp(gtx, theme.BorderWidth))
	call.Add(gtx.Ops)
	access.Add(gtx, bounds, platform.SemanticNode{
		ID: id, Role: platform.RoleTextField, Name: name, Action: "edit",
	}, access.Actions{Editor: ed})
	if gtx.Focused(ed.Tag()) {
		chrome.FocusRing(gtx, p.Text, dims.Size, radius)
	}
	return dims
}

func (r *reviewer) body(gtx layout.Context, env shell.Env) layout.Dimensions {
	p := r.pane
	p.frame++
	p.pxPerDp = max(gtx.Metric.PxPerDp, 0.01)
	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &r.focus)
	r.t.pointerFor(gtx, p, &r.focus)
	rows := make([]*row, 0, len(r.fields))
	for _, f := range r.fields {
		rw := p.row(f.id, synthField)
		rw.field = f
		if f.format == document.FormatPatch && f.complete() && f.base == 0 && len(f.data) != 0 {
			rw.sheet = r.t.reviewDiffSheet(rw, f)
		} else {
			text, err := f.displayText(r.t.loader)
			rw.sheet = sheet{format: f.format, source: text, projectionErr: err}
		}
		if f.format == document.FormatMarkdown && rw.sheet.source == "" {
			rw.sheet.format = document.FormatNotice
		}
		rows = append(rows, rw)
	}
	n := platform.SemanticNode{ID: "review-text", Role: platform.RoleDocument, Name: "Review text", TextContainer: true, TextSelectable: true}
	access.Group(gtx, n, access.Actions{Tag: &r.focus}, func(gtx layout.Context) layout.Dimensions {
		r.t.layoutRows(gtx, env, p, rows)
		r.t.layoutScrollbar(gtx, p)
		return layout.Dimensions{Size: size}
	})
	for _, f := range r.fields {
		f.shown = f.next
	}
	r.revealMatch(p)
	return layout.Dimensions{Size: size}
}

func (r *reviewer) footer(gtx layout.Context, env shell.Env) layout.Dimensions {
	if r.copyAll.Clicked(gtx) && !r.running("copy") {
		r.startCopy()
	}
	if r.export.Clicked(gtx) && !r.running("export") {
		r.startExport()
	}
	r.mu.Lock()
	status := r.status
	r.mu.Unlock()
	return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: env.Theme, Edge: chrome.BarTop, Opaque: env.Opaque}, func(gtx layout.Context) layout.Dimensions {
		inset := layout.Inset{Top: unit.Dp(theme.Space3), Bottom: unit.Dp(theme.Space3), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}
		return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if status == "" {
						return layout.Dimensions{}
					}
					return layout.Inset{Bottom: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return chrome.DrawText(gtx, env.Shaper, caption(r.t.palette.Dim), status)
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return r.t.ctrl.button(gtx, &r.copyAll, "Copy all", r.running("copy"))
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								return r.t.ctrl.button(gtx, &r.export, "Export", r.running("export"))
							})
						}),
					)
				}),
			)
		})
	})
}

func (r *reviewer) focusOrder(gtx layout.Context) {
	clear(r.tags)
	r.tags = append(r.tags[:0], &r.close, r.find.Tag(), &r.search, &r.focus)
	for _, placed := range r.pane.placed {
		r.tags = append(r.tags, placed.focusTags...)
	}
	r.tags = append(r.tags, &r.copyAll, &r.export)
	focused := event.Tag(nil)
	for _, tag := range r.tags {
		if gtx.Focused(tag) {
			focused = tag
			break
		}
	}
	if focused == nil && gtx.Enabled() && r.lastFocus != nil && !slices.Contains(r.tags, r.lastFocus) && gtx.Focused(r.lastFocus) {
		gtx.Execute(key.FocusCmd{Tag: &r.focus})
		focused = &r.focus
	}
	r.lastFocus = focused
}

func (r *reviewer) tab(gtx layout.Context, mods key.Modifiers) {
	n := len(r.tags)
	if n == 0 {
		return
	}
	at := slices.IndexFunc(r.tags, gtx.Focused)
	next := (at + 1) % n
	if mods.Contain(key.ModShift) {
		next = n - 1
		if at >= 0 {
			next = (at - 1 + n) % n
		}
	}
	gtx.Execute(key.FocusCmd{Tag: r.tags[next]})
}

func (r *reviewer) updateFind(gtx layout.Context) bool {
	r.findInput.Clipboard, r.findInput.Wake = r.t.env.Clipboard, r.t.env.Wake
	for {
		ev, ok := r.find.Update(gtx)
		if !ok {
			return true
		}
		switch ev.Kind {
		case editor.Cancel:
			r.shut(gtx)
			return false
		case editor.Submit:
			if !r.running("find") {
				r.startFind()
			}
		case editor.Rejected:
			r.find.TakeRejected()
			r.setStatus(ev.Err.Error())
		case editor.Change, editor.Key:
		}
	}
}

func (r *reviewer) handleKeys(gtx layout.Context) {
	if !r.updateFind(gtx) {
		return
	}
	filters := [...]event.Filter{
		key.FocusFilter{Target: &r.focus},
		key.Filter{Name: key.NameEscape},
		key.Filter{Name: key.NameTab, Optional: key.ModShift},
		key.Filter{Focus: &r.focus, Name: "C", Required: key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: "A", Required: key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: "F", Required: key.ModShortcut},
	}
	for {
		ev, ok := gtx.Event(filters[:]...)
		if !ok {
			return
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if !r.press(gtx, e) {
			return
		}
	}
}

func (r *reviewer) press(gtx layout.Context, e key.Event) bool {
	switch e.Name { //nolint:exhaustive // Gio also accepts arbitrary printable key names.
	case key.NameEscape:
		r.shut(gtx)
		return false
	case key.NameTab:
		r.tab(gtx, e.Modifiers)
	case "C":
		r.copyKeys(gtx)
	case "A":
		r.pane.selectAll()
	case "F":
		gtx.Execute(key.FocusCmd{Tag: r.find.Tag()})
	}
	return true
}

func (r *reviewer) copyKeys(gtx layout.Context) {
	if !r.pane.sel.Selected || !coversAll(r.pane, r.pane.sel.Selection) {
		r.t.copySelection(gtx, r.pane)
		return
	}
	if !r.running("copy") {
		r.startCopy()
	}
}

func (r *reviewer) running(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "copy" && (r.copied != nil || r.copyErr != nil) {
		return true
	}
	for _, j := range r.jobs {
		if j.name == name {
			return true
		}
	}
	return false
}

func (r *reviewer) wake() {
	if r != nil && r.t != nil && r.t.deps.Wake != nil {
		r.t.deps.Wake()
	}
}

func (r *reviewer) commit(gen uint64, apply func()) bool {
	r.mu.Lock()
	if gen != r.gen {
		r.mu.Unlock()
		return false
	}
	apply()
	r.mu.Unlock()
	r.wake()
	return true
}

func (r *reviewer) setStatus(text string) {
	r.mu.Lock()
	r.status = text
	r.mu.Unlock()
}

func (r *reviewer) start(name string, work func(ctx context.Context, gen uint64)) {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	j := &job{cancel: cancel, name: name, gen: r.gen}
	r.jobs = append(r.jobs, j)
	r.mu.Unlock()
	go func() {
		defer cancel()
		work(ctx, j.gen)
		r.mu.Lock()
		for i, other := range r.jobs {
			if other == j {
				r.jobs = append(r.jobs[:i], r.jobs[i+1:]...)
				break
			}
		}
		active := j.gen == r.gen
		r.mu.Unlock()
		if active {
			r.wake()
		}
	}()
}
