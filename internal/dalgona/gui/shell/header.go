//go:build gui

package shell

import (
	"cmp"
	"image"
	"slices"
	"strconv"
	"strings"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	menuLabel     = "Thread actions"
	renameRoute   = "rename"
	archiveRoute  = "archive"
	archivedRoute = "archived"
)

var menuEntries = [...]struct{ label, route string }{
	{"Rename", renameRoute},
	{"Archive", archiveRoute},
	{"Archived threads", archivedRoute},
}

type threadMenu struct {
	toggle widget.Clickable
	items  [len(menuEntries)]widget.Clickable
	list   layout.List
	open   bool
}

type menu struct {
	items  []button
	list   *layout.List
	bounds image.Rectangle
}

func (s *Shell) openTitle(f frame) string {
	if f.open != nil && f.open.Thread.ID != "" {
		return threadTitle(f.open.Thread)
	}
	for _, l := range f.lanes {
		for _, r := range l.rows {
			if r.key == s.open {
				return r.title
			}
		}
	}
	return s.open.Thread
}

func (s *Shell) headerTag(f frame) (Tag, bool) {
	if f.open == nil || f.open.Opening {
		return Tag{}, false
	}
	if stalled(f.open) {
		return Tag{Word: Failed}, true
	}
	t := threadTag(f.open, f.endpoint.Phase)
	t.Point = t.Word == Working && !s.anyModal() && !s.requestShowing()
	return t, true
}

func (s *Shell) requestShowing() bool {
	return s.parts.Request != nil && s.parts.Request.Showing()
}

func (s *Shell) WindowTitle(fr Frame) string {
	if s.open.Thread == "" {
		return "dalgona"
	}
	f := s.prepare(fr)
	t, ok := s.headerTag(f)
	if !ok {
		return "dalgona · " + s.openTitle(f)
	}
	return "dalgona · " + s.openTitle(f) + " · " + t.Name()
}

func (s *Shell) updateHeader(gtx layout.Context, f frame) {
	if parent := s.parentThread(f); pressed(gtx, &s.backTo, false) && parent.Thread != "" {
		s.navigate(parent, false)
	}
	if s.menu.toggle.Clicked(gtx) {
		s.menu.open, s.apps.open, s.band.folderOpen = !s.menu.open, false, false
		if s.menu.open {
			s.focus.request(&s.menu.items[0])
		}
	}
	for i := range s.menu.items {
		if s.menu.items[i].Clicked(gtx) {
			s.menu.open = false
			s.openPanel(Route{Panel: menuEntries[i].route, Thread: s.open}, &s.menu.toggle)
		}
	}
	s.updateInlineRename(gtx, f)
	if s.open.Thread != "" && f.open != nil {
		queued := len(f.view.FollowUps(s.draftKey(s.open)))
		s.band.update(gtx, s, statusValues(f.view, f.open, queued), func(route string, opener *widget.Clickable) {
			s.openPanel(Route{Panel: route, Thread: s.open}, opener)
		})
	}
	s.updateArchived(gtx)
}

func (s *Shell) renameFocused(gtx layout.Context) bool {
	return s.renaming && s.renameEd != nil && gtx.Focused(s.renameEd.Tag())
}

func (s *Shell) startInlineRename(f frame) {
	if s.open.Thread == "" || f.endpoint.Phase != client.PhaseConnected {
		return
	}
	if s.renameEd == nil {
		ed, err := platform.NewEditor(textinput.Policy{
			Lines: textinput.SingleLine,
			Limit: textinput.Limit{Unit: textinput.Bytes, Max: filterByteLimit},
		}, textinput.Draft{})
		if err != nil {
			return
		}
		s.renameEd = ed
	}
	full := s.openTitle(f)
	_ = s.renameEd.SetDraft(textinput.Draft{Text: full, Selection: textinput.Range{Start: 0, End: len(full)}})
	s.renaming = true
	s.renameFor = s.open
	s.focus.request(s.renameEd.Tag())
}

func (s *Shell) updateInlineRename(gtx layout.Context, f frame) {
	if s.renaming && s.renameFor != s.open {
		s.renaming = false
	}
	if s.titleBtn.Clicked(gtx) && !s.renaming {
		s.startInlineRename(f)
		return
	}
	if !s.renaming || s.renameEd == nil {
		return
	}
	s.renameEd.Clipboard, s.renameEd.Wake = s.clipboard, s.wake
	s.drainRenameEditor(gtx)
}

func (s *Shell) drainRenameEditor(gtx layout.Context) {
	for {
		ev, ok := s.renameEd.Update(gtx)
		if !ok {
			return
		}
		switch ev.Kind {
		case platform.EditorCancel:
			s.renaming = false
			s.focus.request(s.restoreTarget())
			return
		case platform.EditorSubmit:
			s.commitInlineRename()
			return
		case platform.EditorChange, platform.EditorKey, platform.EditorRejected:
		}
	}
}

func (s *Shell) commitInlineRename() {
	name := strings.TrimSpace(s.renameEd.Draft().Text)
	s.renaming = false
	s.focus.request(s.restoreTarget())
	if name == "" || s.open.Thread == "" {
		return
	}
	s.renameSeq++
	id := state.CallID("shell-rename-" + strconv.FormatUint(s.renameSeq, 10))
	s.submit(state.Call{ID: id, Endpoint: s.open.Endpoint, Method: "thread/name/set", Params: rpc.ThreadNameSetParams{ThreadID: s.open.Thread, Name: name}})
	s.submit(state.Refresh{Thread: s.open})
	s.notices.transient("Renamed thread to "+name, s.now)
}

func readEscape(gtx layout.Context) bool {
	pressed := false
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if k, isKey := e.(key.Event); isKey && k.State == key.Press {
			pressed = true
		}
	}
}

func (s *Shell) header(gtx layout.Context, f frame) layout.Dimensions {
	if s.open.Thread == "" {
		return s.emptyTopBar(gtx, f)
	}
	compact := gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.StatusCompactWidth)
	block, inline := logical(theme.Space3), logical(theme.Space5)
	if compact {
		block, inline = logical(theme.Space2), logical(theme.Space4)
	}
	return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: f.theme, Edge: chrome.BarBottom}, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Inset{Top: block, Bottom: block, Left: inline, Right: inline}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return s.headerContent(gtx, f, compact)
		})
	})
}

func (s *Shell) headerContent(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	band := func(gtx layout.Context) layout.Dimensions { return s.statusBand(gtx, f, compact) }
	title := func(gtx layout.Context) layout.Dimensions { return s.titleColumn(gtx, f, compact) }
	if compact {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(title),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space2)}.Layout),
			layout.Rigid(band),
		)
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, title),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space4)}.Layout),
		layout.Rigid(band),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.drawerToggleButton(gtx, f.palette) }),
	)
}

func (s *Shell) statusBand(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	if f.open == nil || f.open.Opening {
		return layout.Dimensions{}
	}
	queued := len(f.view.FollowUps(s.draftKey(s.open)))
	gtx.Constraints.Min.X = 0
	return s.band.layout(gtx, s, f.theme, statusValues(f.view, f.open, queued), compact)
}

func (s *Shell) titleColumn(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	parent := s.parentThread(f)
	if !compact && parent.Thread == "" {
		return s.wideTitleRow(gtx, f)
	}
	children := []layout.FlexChild{}
	if parent.Thread != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.backNavigationBar(gtx, f, parent)
			}),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space1)}.Layout),
		)
	}
	titleRow := func(gtx layout.Context) layout.Dimensions {
		var rowChildren []layout.FlexChild
		if s.needsSidebarToggle() {
			rowChildren = append(rowChildren,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return s.sidebarToggleButton(gtx, f.palette)
				}),
				layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			)
		}
		rowChildren = append(rowChildren, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.titleText(gtx, f, compact)
		}))
		if compact {
			rowChildren = append(rowChildren,
				layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return s.drawerToggleButton(gtx, f.palette)
				}),
			)
		}
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, rowChildren...)
	}
	children = append(children,
		layout.Rigid(titleRow),
		layout.Rigid(layout.Spacer{Height: logical(theme.Space1)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.stateLine(gtx, f) }),
	)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (s *Shell) wideTitleRow(gtx layout.Context, f frame) layout.Dimensions {
	children := []layout.FlexChild{}
	if s.needsSidebarToggle() {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.sidebarToggleButton(gtx, f.palette) }),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
		)
	}
	children = append(children,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return s.titleText(gtx, f, false) }),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space3)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.stateLine(gtx, f) }),
	)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (s *Shell) backNavigationBar(gtx layout.Context, f frame, parent state.ThreadKey) layout.Dimensions {
	return s.control(gtx, f.palette, button{
		click: &s.backTo,
		label: backPrefix + s.backTitle(f, parent),
		id:    "thread-back-parent",
	})
}

func (s *Shell) parentThread(f frame) state.ThreadKey {
	if s.open.Thread == "" {
		return state.ThreadKey{}
	}
	if id := declaredParentID(f, s.open); id != "" && id != s.open.Thread {
		return state.ThreadKey{Endpoint: s.open.Endpoint, Thread: id}
	}
	if parent, ok := findParentByChildren(f.view, s.open); ok {
		return parent
	}
	if s.back.Thread != "" && s.back != s.open {
		return s.back
	}
	return state.ThreadKey{}
}

func declaredParentID(f frame, open state.ThreadKey) string {
	if f.open != nil && f.open.Thread.ParentThreadID != "" {
		return f.open.Thread.ParentThreadID
	}
	if sum, ok := f.view.Summary(open); ok {
		return sum.ParentThreadID
	}
	return ""
}

func findParentByChildren(v *state.View, child state.ThreadKey) (state.ThreadKey, bool) {
	hasChild := func(c state.Child) bool { return c.Thread == child }
	for _, key := range v.Threads() {
		if key.Endpoint != child.Endpoint || key == child {
			continue
		}
		if tv, ok := v.Thread(key); ok && slices.ContainsFunc(tv.Children, hasChild) {
			return key, true
		}
	}
	return state.ThreadKey{}, false
}

func (s *Shell) backTitle(f frame, parent state.ThreadKey) string {
	if tv, ok := f.view.Thread(parent); ok && tv.Thread.ID != "" {
		return threadTitle(tv.Thread)
	}
	if sum, ok := f.view.Summary(parent); ok {
		return threadTitle(sum)
	}
	for _, l := range f.lanes {
		for _, r := range l.rows {
			if r.key == parent {
				return r.title
			}
		}
	}
	return cmp.Or(parent.Thread, "parent thread")
}

func (s *Shell) titleText(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	if s.renaming && s.renameEd != nil {
		return s.inlineRenameField(gtx, f.palette)
	}
	p := f.palette
	full := s.openTitle(f)
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeHeading,
		Leading: theme.LeadingQuestion, Tracking: theme.TrackingTitle, Color: p.Text, MaxLines: 1,
	}
	if compact {
		st.MaxLines = 2
	}
	canRename := f.endpoint.Phase == client.PhaseConnected
	tipText := full
	if canRename {
		tipText = full + " · Click to rename"
	}
	return s.titleTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tipText, Hovered: s.titleBtn.Hovered(),
	}, func(gtx layout.Context) layout.Dimensions {
		return s.titleBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			padX, padY := chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.Space1)/2
			inner := gtx
			inner.Constraints.Min = image.Point{}
			inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
			call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.shaper, st, full)
			})
			size := dims.Size.Add(image.Pt(2*padX, 2*padY))
			box := image.Rectangle{Max: size}
			if canRename && s.titleBtn.Hovered() {
				chrome.RowHover(gtx, p, box, chrome.Dp(gtx, theme.RadiusControl), false)
			}
			if canRename {
				chrome.Cursor(gtx, box, pointer.CursorPointer)
			}
			defer clip.Rect(box).Push(gtx.Ops).Pop()
			semantic.LabelOp(full).Add(gtx.Ops)
			chrome.Place(gtx, image.Pt(padX, padY), call)
			if canRename {
				access.Add(gtx, box, platform.SemanticNode{
					ID: "thread-title-rename", Role: platform.RoleButton, Name: "Rename " + full, Action: "activate",
				}, access.Actions{Click: &s.titleBtn})
			}
			return layout.Dimensions{Size: size}
		})
	})
}

func (s *Shell) inlineRenameField(gtx layout.Context, p theme.Palette) layout.Dimensions {
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, edDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.renameEd.Layout(gtx, platform.EditorStyle{
			Shaper:    s.shaper,
			Font:      font(platform.TitleFace, theme.WeightControl),
			Size:      unit.Sp(theme.SizeHeading),
			Text:      chrome.Material(gtx, p.Text),
			Selection: chrome.Material(gtx, p.Tone),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(chrome.Dp(gtx, theme.ControlHeight), edDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Surface, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-edDims.Size.Y)/2), call)
	access.Add(gtx, box, platform.SemanticNode{
		ID: "rename-thread-inline", Role: platform.RoleTextField, Name: "Rename thread", Action: "edit",
	}, access.Actions{Editor: s.renameEd})
	return layout.Dimensions{Size: size}
}

func (s *Shell) stateLine(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	items := []layout.Widget{}
	if t, ok := s.headerTag(f); ok {
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return drawTag(gtx, tagDraw{shaper: s.shaper, name: f.theme, hue: f.theme.Point(s.open.Thread), tag: t, still: f.still, inactive: f.inactive})
		})
	}
	if line := endpointLine(f); line != "" {
		st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: phaseColor(p, f.endpoint.Phase), MaxLines: 1}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, st, line) })
	}
	items = append(items, func(gtx layout.Context) layout.Dimensions { return s.menuButton(gtx, f) })
	return wrapRow(gtx, theme.Space3, items...)
}

func endpointLine(f frame) string {
	label := cmp.Or(f.endpoint.Label, string(f.endpoint.ID))
	if f.endpoint.Phase != client.PhaseConnected {
		return label + " · " + phaseWord(f.endpoint.Phase)
	}
	if len(f.view.Endpoints()) > 1 {
		return label
	}
	return ""
}

func (s *Shell) menuButton(gtx layout.Context, f frame) layout.Dimensions {
	toggle := button{click: &s.menu.toggle, label: menuLabel, id: "thread-commands", expandable: true, expanded: s.menu.open}
	if !s.menu.open {
		return s.dropdown(gtx, f, toggle, menu{})
	}
	items := make([]button, len(menuEntries))
	for i, e := range menuEntries {
		items[i] = button{click: &s.menu.items[i], label: e.label, role: platform.RoleMenuItem}
	}
	return s.dropdown(gtx, f, toggle, menu{items: items, list: &s.menu.list})
}

func (s *Shell) dropdown(gtx layout.Context, f frame, toggle button, m menu) layout.Dimensions {
	dims := s.control(gtx, f.palette, toggle)
	if len(m.items) == 0 || s.anyModal() {
		return dims
	}
	card := op.Record(gtx.Ops)
	func() {
		defer op.Offset(image.Pt(0, dims.Size.Y+chrome.Dp(gtx, theme.Space1))).Push(gtx.Ops).Pop()
		s.menuCard(gtx, f, m)
	}()
	op.Defer(gtx.Ops, card.Stop())
	return dims
}

func (s *Shell) menuCard(gtx layout.Context, f frame, m menu) layout.Dimensions {
	p := f.palette
	pad := chrome.Dp(gtx, theme.Space2)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	if !m.bounds.Empty() {
		inner.Constraints.Max = image.Pt(max(0, m.bounds.Dx()-2*pad), max(chrome.Dp(gtx, theme.ControlHeight), m.bounds.Max.Y-2*pad))
	}
	wide := 0
	for _, b := range m.items {
		wide = max(wide, b.width(inner, s.shaper, p))
	}
	itemRadius := chrome.InnerRadiusDp(theme.RadiusCard, theme.Space2)
	m.list.Axis = layout.Vertical
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return m.list.Layout(gtx, len(m.items), func(gtx layout.Context, i int) layout.Dimensions {
			b := m.items[i]
			b.wide, b.radius = wide, itemRadius
			return access.Scrollable(gtx, m.list, i, func(gtx layout.Context) layout.Dimensions { return s.control(gtx, p, b) })
		})
	})
	size := dims.Size.Add(image.Pt(2*pad, 2*pad))
	if !m.bounds.Empty() {
		defer op.Offset(image.Pt(max(m.bounds.Min.X, min(0, m.bounds.Max.X-size.X)), 0)).Push(gtx.Ops).Pop()
	}
	card := image.Rectangle{Max: size}
	chrome.PaintCard(gtx, f.theme, card, chrome.Dp(gtx, theme.RadiusCard))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	return layout.Dimensions{Size: size}
}

func (s *Shell) archivedEntry(f frame) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: logical(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, f.palette, button{click: &s.archived, label: "Archived threads"})
		})
	}
}

func (s *Shell) updateArchived(gtx layout.Context) {
	if pressed(gtx, &s.archived, false) {
		s.openPanel(Route{Panel: archivedRoute, Thread: state.ThreadKey{}}, &s.archived)
	}
}
