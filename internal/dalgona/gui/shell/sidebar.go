//go:build gui

package shell

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strings"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	sidebarDefaultWidth theme.Dp = 272
	sidebarResizeEdge   theme.Dp = 4

	sidebarToggleLabel    = "Show sidebar"
	sidebarCollapseLabel  = "Hide sidebar"
	waitingFilterLabel    = "Waiting"
	noWaitingText         = "No threads are waiting for input."
	incompleteWaitingText = "Only loaded threads were checked for waiting requests."
	waitingMovedText      = "The waiting list changed. Choose the next thread again."
	filterFieldLabel      = "Filter threads"
	filterPlaceholder     = "Filter threads…"
	filterByteLimit       = 256
)

type sidebarState struct {
	width       int
	collapsed   bool
	drawerOpen  bool
	narrow      bool
	wideSlide   chrome.Transition
	drawerSlide chrome.Transition
	resize      gesture.Drag
	resizing    bool
	resizeBase  int
	resizeStart float32
	scrim       gesture.Click
	guard       int
	toggle      widget.Clickable
	toggleTip   chrome.Tooltip
	collapse    widget.Clickable
	collapseTip chrome.Tooltip
	waitingBtn  widget.Clickable
	waitingOnly bool
	filter      *editor.Editor
	filterInput *platform.EditorInput
	onChange    func(width int, collapsed bool)
}

func newSidebarState(width int, collapsed bool, onChange func(int, bool)) sidebarState {
	w := clampSidebarWidth(width)
	st := sidebarState{
		width:     w,
		collapsed: collapsed,
		onChange:  onChange,
	}
	if collapsed {
		st.wideSlide.Jump(0)
	} else {
		st.wideSlide.Jump(1)
	}
	st.drawerSlide.Jump(0)
	return st
}

func clampSidebarWidth(w int) int {
	if w <= 0 {
		return int(sidebarDefaultWidth)
	}
	return min(max(w, int(theme.RailMin)), int(theme.RailMax))
}

func (st *sidebarState) ensureFilter() *editor.Editor {
	if st.filter != nil {
		return st.filter
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(textinput.Policy{
		Lines: textinput.SingleLine,
		Limit: textinput.Limit{Unit: textinput.Bytes, Max: filterByteLimit},
	}, textinput.Draft{}, source)
	if err == nil {
		st.filter, st.filterInput = ed, source
	}
	return st.filter
}

func (st *sidebarState) query() string {
	if st.filter == nil {
		return ""
	}
	return strings.TrimSpace(st.filter.Draft().Text)
}

func (st *sidebarState) filterFocused(gtx layout.Context) bool {
	return st.filter != nil && gtx.Focused(st.filter.Tag())
}

func (s *Shell) SidebarState() (width int, collapsed bool) {
	return s.sidebar.width, s.sidebar.collapsed
}

func (s *Shell) ToggleSidebar() {
	if s.sidebar.narrow {
		s.sidebar.drawerOpen = !s.sidebar.drawerOpen
		return
	}
	s.sidebar.collapsed = !s.sidebar.collapsed
	s.notifySidebar()
}

func (s *Shell) notifySidebar() {
	if s.sidebar.onChange != nil {
		s.sidebar.onChange(s.sidebar.width, s.sidebar.collapsed)
	}
}

func (s *Shell) updateSidebar(gtx layout.Context) {
	if s.sidebar.toggle.Clicked(gtx) {
		s.ToggleSidebar()
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.sidebar.collapse.Clicked(gtx) {
		if s.sidebar.narrow {
			s.sidebar.drawerOpen = false
		} else {
			s.sidebar.collapsed = true
			s.notifySidebar()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.sidebar.waitingBtn.Clicked(gtx) {
		s.sidebar.waitingOnly = !s.sidebar.waitingOnly
	}
	s.updateFilterEditor(gtx)
	s.updateDrawerScrim(gtx)
}

func (s *Shell) updateFilterEditor(gtx layout.Context) {
	ed := s.sidebar.filter
	if ed == nil {
		return
	}
	s.sidebar.filterInput.Clipboard, s.sidebar.filterInput.Wake = s.clipboard, s.wake
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			return
		}
		if ev.Kind == editor.Cancel {
			_ = ed.SetDraft(textinput.Draft{})
			s.focus.request(s.restoreTarget())
		}
	}
}

func (s *Shell) updateDrawerScrim(gtx layout.Context) {
	for {
		ev, ok := s.sidebar.scrim.Update(gtx.Source)
		if !ok {
			return
		}
		if ev.Kind == gesture.KindClick && s.sidebar.drawerOpen {
			s.sidebar.drawerOpen = false
			gtx.Execute(op.InvalidateCmd{})
		}
	}
}

func (s *Shell) sidebarLimit(gtx layout.Context) int {
	if !s.drawerDocked() {
		return int(theme.RailMax)
	}
	room := gtx.Constraints.Max.X - chrome.Dp(gtx, theme.WorkspaceMinWidth) - chrome.Dp(gtx, theme.DrawerMinWidth)
	return min(int(theme.RailMax), int(float32(room)/max(gtx.Metric.PxPerDp, 0.01)))
}

func (s *Shell) updateSidebarResize(gtx layout.Context) {
	limits := dividerRange{int(theme.RailMin), s.sidebarLimit(gtx), 1}
	current := min(s.sidebar.width, limits.upper)
	if next := limits.width(gtx, &s.sidebar.resize, current); next != current {
		s.setSidebarWidth(gtx, next)
	}
	pxPerDp := max(gtx.Metric.PxPerDp, 0.01)
	for {
		ev, ok := s.sidebar.resize.Update(gtx.Metric, gtx.Source, gesture.Horizontal)
		if !ok {
			return
		}
		switch ev.Kind {
		case pointer.Press:
			s.sidebar.resizing = true
			s.sidebar.resizeBase = current
			s.sidebar.resizeStart = ev.Position.X
		case pointer.Drag:
			if !s.sidebar.resizing {
				s.sidebar.resizing = true
				s.sidebar.resizeBase = current
				s.sidebar.resizeStart = ev.Position.X
			}
			deltaDp := int(math.Round(float64((ev.Position.X - s.sidebar.resizeStart) / pxPerDp)))
			s.setSidebarWidth(gtx, min(limits.upper, s.sidebar.resizeBase+deltaDp))
		case pointer.Release, pointer.Cancel:
			s.sidebar.resizing = false
		case pointer.Move, pointer.Enter, pointer.Leave, pointer.Scroll:
		}
	}
}

func (s *Shell) setSidebarWidth(gtx layout.Context, width int) {
	if next := clampSidebarWidth(width); next != s.sidebar.width {
		s.sidebar.width = next
		s.notifySidebar()
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (s *Shell) paintResizeEdge(gtx layout.Context, p theme.Palette, x, height int) {
	edgeW := chrome.Dp(gtx, sidebarResizeEdge)
	left := max(0, x-edgeW/2)
	rect := image.Rect(left, 0, left+edgeW, height)
	s.divider(gtx, p, rect, &s.sidebar.resize, "Sidebar width")
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	if s.sidebar.resizing {
		chrome.FillRect(gtx, p.Strong, image.Rect(x-chrome.Dp(gtx, theme.BorderWidth), 0, x+chrome.Dp(gtx, theme.BorderWidth), height))
	}
}

func (s *Shell) sidebarHeader(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	title := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading,
		Leading: theme.LeadingTight, Tracking: theme.TrackingTitle, Color: p.Text, MaxLines: 1,
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.sidebarTopRow(gtx, f, title)
		}),
		layout.Rigid(layout.Spacer{Height: logical(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.sidebarStartRow(gtx, p)
		}),
		layout.Rigid(layout.Spacer{Height: logical(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.sidebarTriageRow(gtx, f)
		}),
	)
}

func (s *Shell) sidebarTopRow(gtx layout.Context, f frame, title chrome.TextStyle) layout.Dimensions {
	p := f.palette
	trailing := 0
	dims := layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.shaper, title, "dalgona")
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := s.appMenuButton(gtx, f)
			trailing += d.Size.X
			return d
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := s.collapseButton(gtx, p)
			trailing += d.Size.X + chrome.Dp(gtx, theme.Space1)
			return d
		}),
	)
	s.anchorAppMenu(gtx, dims.Size, trailing)
	return dims
}

func (s *Shell) sidebarStartRow(gtx layout.Context, p theme.Palette) layout.Dimensions {
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, p, button{
				click:   &s.nav.start,
				label:   startLabel,
				display: "+ " + startLabel,
				variant: secondary,
				wide:    gtx.Constraints.Max.X,
			})
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.paletteTriggerButton(gtx, p)
		}),
	)
}

func (s *Shell) collapseButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	tip := sidebarCollapseLabel + " (" + shortcutText("Mod+B") + ")"
	return s.sidebar.collapseTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.sidebar.collapse.Hovered(), Focused: gtx.Focused(&s.sidebar.collapse), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.sidebar.collapse,
			label:   sidebarCollapseLabel,
			display: "«",
			variant: quiet,
		})
	})
}

func (s *Shell) sidebarToggleButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	tip := sidebarToggleLabel + " (" + shortcutText("Mod+B") + ")"
	return s.sidebar.toggleTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.sidebar.toggle.Hovered(), Focused: gtx.Focused(&s.sidebar.toggle),
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.sidebar.toggle,
			label:   sidebarToggleLabel,
			display: "☰",
			variant: quiet,
		})
	})
}

func (s *Shell) sidebarTriageRow(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	waitingCount := f.view.KnownRequests()
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.filterField(gtx, p)
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.waitingPill(gtx, p, waitingCount)
		}),
	)
}

func (s *Shell) filterField(gtx layout.Context, p theme.Palette) layout.Dimensions {
	ed := s.sidebar.ensureFilter()
	if ed == nil {
		return layout.Dimensions{}
	}
	s.focus.drawn(gtx, ed.Tag())
	focused := gtx.Focused(ed.Tag())
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	minH := chrome.Dp(gtx, theme.ControlHeight)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, edDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return ed.Layout(gtx, editor.Style{
			Shaper:          s.shaper,
			Font:            font(platform.ProseFace, theme.WeightText),
			Size:            unit.Sp(theme.SizeSmall),
			Text:            chrome.Material(gtx, p.Text),
			Selection:       chrome.Material(gtx, p.Tone),
			Placeholder:     filterPlaceholder,
			PlaceholderText: chrome.Material(gtx, p.Dim),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(minH, edDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Surface, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-edDims.Size.Y)/2), call)
	if focused {
		chrome.FocusRing(gtx, p.Text, size, radius)
	}
	access.Add(gtx, box, platform.SemanticNode{
		ID: "sidebar-filter", Role: platform.RoleTextField, Name: filterFieldLabel, Placeholder: filterPlaceholder, Action: "edit",
	}, access.Actions{Editor: ed})
	return layout.Dimensions{Size: size}
}

func (s *Shell) waitingPill(gtx layout.Context, p theme.Palette, count int) layout.Dimensions {
	display := waitingFilterLabel
	if count > 0 {
		display = fmt.Sprintf("%s %d", waitingFilterLabel, count)
	}
	v := quiet
	if s.sidebar.waitingOnly {
		v = secondary
	}
	return s.control(gtx, p, button{
		click:   &s.sidebar.waitingBtn,
		label:   waitingFilterLabel,
		display: display,
		variant: v,
		note:    waitingPillNote(s.sidebar.waitingOnly, count),
	})
}

func waitingPillNote(active bool, count int) string {
	stateWord := "off"
	if active {
		stateWord = "active"
	}
	if count == 0 {
		return "Filter waiting threads (" + stateWord + ")"
	}
	return fmt.Sprintf("Filter waiting threads (%s, %d waiting)", stateWord, count)
}

type waitingTarget struct {
	thread     state.ThreadKey
	generation client.Generation
	request    state.RequestKey
	arrival    uint64
}

func nextWaiting(v *state.View, current state.ThreadKey) (waitingTarget, string) {
	waiting := v.WaitingFamilies()
	open := v.Family(current)
	start := 1 + slices.IndexFunc(waiting, func(w state.WaitingFamily) bool { return w.Root == open })
	for i := range waiting {
		next := waiting[(start+i)%len(waiting)]
		if next.Head == nil {
			ep, _ := v.Endpoint(next.Target.Endpoint)
			return waitingTarget{thread: next.Target, generation: ep.Link.Generation}, ""
		}
		if !next.Head.Answered {
			return waitingTarget{
				thread: next.Target, generation: next.Head.Link.Generation,
				request: next.Head.Key, arrival: next.Head.Arrival,
			}, ""
		}
	}
	if len(waiting) > 0 {
		return waitingTarget{}, "Sent responses are awaiting confirmation."
	}
	if v.Incomplete() {
		return waitingTarget{}, incompleteWaitingText
	}
	return waitingTarget{}, noWaitingText
}

func (s *Shell) jumpNextWaiting(next waitingTarget, reason string) {
	if reason != "" {
		s.notices.transient(reason, s.now)
		return
	}
	s.navigate(next.thread, false)
}

func (s *Shell) layoutNarrowDrawer(gtx layout.Context, f frame) {
	target := float32(0)
	if s.sidebar.drawerOpen {
		target = 1
	}
	s.sidebar.drawerSlide.Set(target, f.still)
	progress := s.sidebar.drawerSlide.Value(gtx, f.still)
	if progress <= 0 {
		return
	}
	size := gtx.Constraints.Max
	scrim := image.Rectangle{Max: size}
	fill := chrome.ScrimFill(f.theme, f.opaque)
	if !chrome.OpaqueChrome(f.theme, f.opaque) {
		fill.A = uint8(math.Round(float64(fill.A) * float64(progress)))
	}
	chrome.FillRect(gtx, fill, scrim)
	scrimStack := clip.Rect(scrim).Push(gtx.Ops)
	s.sidebar.scrim.Add(gtx.Ops)
	scrimStack.Pop()
	drawerW := min(chrome.Dp(gtx, theme.ThreadListStackCap), max(chrome.Dp(gtx, theme.RailMin), size.X-chrome.Dp(gtx, theme.Space8)))
	drawerW = min(drawerW, size.X)
	shownW := int(math.Round(float64(drawerW) * float64(progress)))
	if shownW <= 0 {
		return
	}
	s.apps.ground, s.apps.window = 0, size
	drawerClip := clip.Rect(image.Rect(0, 0, shownW, size.Y)).Push(gtx.Ops)
	off := op.Offset(image.Pt(shownW-drawerW, 0)).Push(gtx.Ops)
	drainPointerGuard(gtx, &s.sidebar.guard, image.Rect(0, 0, drawerW, size.Y))
	navGtx := gtx
	navGtx.Constraints = layout.Exact(image.Pt(drawerW, size.Y))
	s.navigation(navGtx, f, size.Y)
	off.Pop()
	drawerClip.Pop()
}

func (s *Shell) filterRowMatches(l lane, r laneRow, query string) bool {
	if r.attention {
		return true
	}
	if s.sidebar.waitingOnly {
		return false
	}
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	fields := []string{r.title, r.preview, r.cwd, r.model, r.tag.Label(), l.endpoint.Label}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), q) {
			return true
		}
	}
	return false
}

func (s *Shell) emptyTopBar(gtx layout.Context, f frame) layout.Dimensions {
	if !s.needsSidebarToggle() {
		return layout.Dimensions{}
	}
	return layout.Inset{Top: logical(theme.Space3), Left: logical(theme.Space4), Right: logical(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.sidebarToggleButton(gtx, f.palette)
			}),
		)
	})
}

func (s *Shell) needsSidebarToggle() bool {
	return s.sidebar.narrow || s.sidebar.collapsed
}

func (s *Shell) sidebarEscape(gtx layout.Context) bool {
	if !s.sidebar.drawerOpen || s.anyModal() || s.menuOpen() {
		return false
	}
	if readEscape(gtx) {
		s.sidebar.drawerOpen = false
		return true
	}
	return false
}

func (s *Shell) updateGlobalShortcuts(gtx layout.Context, f frame) bool {
	if s.close.asking() || s.switching.asking() || s.panel.active() || s.transcriptModal() {
		return false
	}
	if s.drawerModal() {
		return s.pollDrawerToggle(gtx)
	}
	if s.pollPaletteToggle(gtx) {
		return true
	}
	if s.palette.open {
		return false
	}
	return s.pollWindowShortcuts(gtx, f)
}

func (s *Shell) pollPaletteToggle(gtx layout.Context) bool {
	filters := []event.Filter{
		key.Filter{Name: "K", Required: key.ModShortcut},
		key.Filter{Name: "P", Required: key.ModShortcut | key.ModShift},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return false
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			s.togglePalette(nil)
			return true
		}
	}
}

func (s *Shell) pollWindowShortcuts(gtx layout.Context, f frame) bool {
	filters := []event.Filter{
		key.Filter{Name: "N", Required: key.ModShortcut},
		key.Filter{Name: ",", Required: key.ModShortcut},
		key.Filter{Name: "B", Required: key.ModShortcut},
		key.Filter{Name: "D", Required: key.ModShortcut | key.ModShift},
		key.Filter{Name: "A", Required: key.ModShortcut | key.ModShift},
	}
	if s.open.Thread != "" && s.parts.Transcript != nil && !gtx.Focused(s.parts.Transcript.FocusTag()) {
		filters = append(filters, key.Filter{Name: "F", Required: key.ModShortcut})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return false
		}
		k, isKey := ev.(key.Event)
		if !isKey || k.State != key.Press {
			continue
		}
		if s.dispatchWindowShortcut(gtx, f, k.Name) {
			return true
		}
	}
}

func (s *Shell) dispatchWindowShortcut(gtx layout.Context, f frame, name key.Name) bool {
	switch string(name) {
	case "N":
		s.openPanel(s.startRoute(s.open.Endpoint), nil)
	case ",":
		s.openPanel(Route{Panel: settingsRoute, Thread: s.open}, nil)
	case "B":
		s.ToggleSidebar()
	case "D":
		s.ToggleDrawer()
	case "A":
		s.jumpNextWaiting(nextWaiting(f.view, s.open))
	case "F":
		s.triggerTranscriptFind()
		if s.parts.Transcript != nil {
			gtx.Execute(key.FocusCmd{Tag: s.parts.Transcript.FocusTag()})
		}
	default:
		return false
	}
	return true
}

func (s *Shell) triggerTranscriptFind() {
	if s.open.Thread == "" || s.parts.Transcript == nil {
		return
	}
	s.pendingFind = true
	if opener, ok := s.parts.Transcript.(FindOpener); ok {
		opener.OpenFind()
	}
	s.focus.request(s.parts.Transcript.FocusTag())
}

func attentionBadge(gtx layout.Context, shaper *text.Shaper, p theme.Palette, text string) layout.Dimensions {
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.BorderWidth)*2
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.WarningText, MaxLines: 1,
	}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, shaper, st, text)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.StrokeRRect(gtx, p.WarningText, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size}
}

func folderLabel(cwd string) string {
	parts := strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}
