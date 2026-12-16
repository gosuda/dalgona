//go:build gui

package shell

import (
	"image"
	"image/color"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	transcriptLabel = "Transcript"
	dockLabel       = "Composer dock"
	skipLabel       = "Skip to transcript"
	backPrefix      = "Back to "
	helpRoute       = "help"
)

type Widget interface {
	Layout(gtx layout.Context, env Env) layout.Dimensions
}

type Panel interface {
	Widget
	Opened(r Route)
}

type Focusable interface {
	Widget
	FocusTag() event.Tag
}

type Request interface {
	Widget
	Showing() bool
	FocusReleased() bool
}

type Settler interface {
	Settle(env Env)
}

type Parts struct {
	Transcript Focusable
	Request    Request
	Composer   Focusable
	Panels     map[string]Panel
	Settlers   []Settler
}

type Config struct {
	Shaper           *text.Shaper
	Window           state.WindowID
	Submit           func(state.Intent)
	Announce         func(platform.Announcement)
	Clipboard        func() platform.ClipboardReader
	Wake             func()
	NewWindow        func()
	CloseWindow      func()
	SidebarWidth     int
	SidebarCollapsed bool
	OnSidebarChange  func(width int, collapsed bool)
	DrawerWidth      int
	OnDrawerChange   func(width int)
	Parts            Parts
}

type Frame struct {
	Theme    theme.Name
	View     *state.View
	Still    bool
	Inactive bool
	Opaque   bool
}

type frame struct {
	theme    theme.Name
	palette  theme.Palette
	view     *state.View
	still    bool
	inactive bool
	opaque   bool
	lanes    []lane
	open     *state.ThreadView
	endpoint state.EndpointView
	env      Env
}

type Shell struct {
	shaper        *text.Shaper
	window        state.WindowID
	submitTo      func(state.Intent)
	announced     func(platform.Announcement)
	clipboard     func() platform.ClipboardReader
	wake          func()
	newWindow     func()
	closeWindow   func()
	exitPrefix    string
	exitText      string
	commands      access.WindowCommands
	commandValues map[string]any
	tooltips      []*chrome.Tooltip
	parts         Parts
	view          *state.View

	open      state.ThreadKey
	back      state.ThreadKey
	switching switching

	nav         navigator
	sidebar     sidebarState
	drawer      drawerState
	palette     commandPalette
	band        band
	notices     noticeStack
	subagents   subagentDock
	panel       panelHost
	focus       focusTrack
	channels    channels
	pendingFind bool

	dock        layout.List
	panelBody   layout.List
	emptyMark   *figure.Canvas
	titleBtn    widget.Clickable
	titleTip    chrome.Tooltip
	renaming    bool
	renameEd    *editor.Editor
	renameInput *platform.EditorInput
	renameFor   state.ThreadKey
	renameSeq   uint64
	backTo      widget.Clickable
	skip        widget.Clickable
	start       widget.Clickable
	archived    widget.Clickable
	menu        threadMenu
	apps        appMenu
	context     string
	connects    map[client.EndpointID]*widget.Clickable
	now         time.Time
	still       bool

	composerUsable bool

	close       closeFlow
	keepOpen    widget.Clickable
	closeAnyway widget.Clickable
}

func New(c Config) *Shell {
	return &Shell{
		shaper:      c.Shaper,
		window:      c.Window,
		submitTo:    c.Submit,
		announced:   c.Announce,
		clipboard:   c.Clipboard,
		wake:        c.Wake,
		newWindow:   c.NewWindow,
		closeWindow: c.CloseWindow,
		parts:       c.Parts,
		nav:         newNavigator(),
		sidebar:     newSidebarState(c.SidebarWidth, c.SidebarCollapsed, c.OnSidebarChange),
		drawer:      newDrawerState(c.DrawerWidth, c.OnDrawerChange),
		notices:     newNoticeStack(),
		focus:       newFocusTrack(),
		dock:        layout.List{Axis: layout.Vertical},
		panelBody:   layout.List{Axis: layout.Vertical},
		connects:    map[client.EndpointID]*widget.Clickable{},
	}
}

func (s *Shell) Open() state.ThreadKey { return s.open }

func (s *Shell) Show(key state.ThreadKey) { s.navigate(key, false) }

func (s *Shell) Adopt(key state.ThreadKey) { s.open = key }

func (s *Shell) submit(i state.Intent) {
	if s.submitTo != nil {
		s.submitTo(i)
	}
}

func (s *Shell) draftKey(k state.ThreadKey) state.DraftKey {
	return state.DraftKey{Endpoint: k.Endpoint, Window: s.window, Thread: k.Thread}
}

func (s *Shell) prepare(fr Frame) frame {
	s.view = fr.View
	s.still = fr.Still
	s.settleSwitch()
	if s.nav.source != fr.View {
		clear(s.nav.entries[:cap(s.nav.entries)])
		s.nav.source = fr.View
		s.nav.prepared = projectLanes(fr.View)
		s.nav.prune()
	}
	f := frame{theme: fr.Theme, palette: fr.Theme.Palette(), view: fr.View, still: fr.Still, inactive: fr.Inactive, opaque: fr.Opaque, lanes: s.nav.prepared}
	s.clearMissing(f)
	if s.open.Thread != "" {
		f.open, _ = fr.View.Thread(s.open)
		f.endpoint, _ = endpointOf(fr.View, s.open.Endpoint)
	}
	f.env = Env{
		Theme: fr.Theme, Shaper: s.shaper, View: fr.View, Submit: s.submit, Window: s.window, Thread: s.open,
		Navigate:    func(k state.ThreadKey) { s.navigate(k, true) },
		Open:        func(r Route) { s.openPanel(r, nil) },
		Close:       s.closePanel,
		CloseWindow: s.exit,
		Quote:       s.quoteToComposer,
		Announce:    s.announce,
		Clipboard:   s.clipboard,
		Wake:        s.wake,
		Still:       fr.Still,
		Opaque:      fr.Opaque,
		Inactive:    fr.Inactive,
		Deciding:    s.requestShowing(),
	}
	s.composerUsable = usableComposer(f)
	return f
}

func (s *Shell) withWindowCommands(gtx layout.Context) layout.Context {
	if s.commandValues == nil {
		s.commandValues = map[string]any{access.WindowCommandsKey: &s.commands}
	}
	if gtx.Values == nil {
		gtx.Values = s.commandValues
	} else {
		gtx.Values[access.WindowCommandsKey] = &s.commands
	}
	gtx.Values[chrome.TooltipsKey] = &s.tooltips
	if s.commands.Focus == nil {
		s.commands.Focus = s.focus.focusedNow
	}
	return gtx
}

func (s *Shell) Layout(gtx layout.Context, fr Frame) bool {
	s.now = gtx.Now
	s.sidebar.narrow = gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.ShellStackWidth)
	if !s.sidebar.narrow {
		s.sidebar.drawerOpen = false
	}
	s.syncDrawerViewport(gtx)
	f := s.prepare(fr)
	gtx = s.withWindowCommands(gtx)
	s.focus.begin(gtx)
	for _, p := range s.parts.Settlers {
		p.Settle(f.env)
	}
	confirmed := s.update(gtx, f)
	if s.pendingFind {
		f.env.FindRequested = true
		s.pendingFind = false
	}
	f.env.Modal = s.modal()
	f.env.TextInputFocused = s.textInputFocused(gtx) || s.menuOpen()
	background := gtx
	if f.env.Modal {
		background = access.Hide(gtx)
	}
	chrome.FillRect(gtx, f.palette.Canvas, image.Rectangle{Max: gtx.Constraints.Max})
	if !s.sidebar.narrow {
		s.layoutColumns(background, f)
	} else {
		s.layoutNarrow(background, f)
	}
	s.drawerEscape(gtx)
	s.overlay(gtx, f)
	if len(s.tooltips) > 0 {
		s.dismissTooltips(gtx)
	}
	s.focus.end(gtx, s.restoreTarget(), f.env.Modal)
	s.flushAnnouncements()
	if due := s.nextWakeup(gtx.Now); due.After(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: due})
	}
	return confirmed
}

func (s *Shell) dismissTooltips(gtx layout.Context) {
	if readEscape(gtx) {
		for _, tip := range s.tooltips {
			tip.Dismiss()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	clear(s.tooltips)
	s.tooltips = s.tooltips[:0]
}

func (s *Shell) nextWakeup(now time.Time) time.Time {
	due := s.channels.announcer.Due()
	if exp := s.notices.nextExpiry(); !exp.IsZero() && (due.IsZero() || exp.Before(due)) {
		due = exp
	}
	if sub := s.subagents.nextDue(now); !sub.IsZero() && (due.IsZero() || sub.Before(due)) {
		due = sub
	}
	if due.After(now) {
		return due
	}
	return time.Time{}
}

func (s *Shell) update(gtx layout.Context, f frame) bool {
	s.readExit(gtx)
	s.commands.Focus = nil
	s.trackContext(gtx)
	s.updateSidebar(gtx)
	s.updateSidebarResize(gtx)
	s.updateDrawer(gtx)
	s.updatePalette(gtx, f)
	s.updateLanes(gtx, f.lanes)
	s.updateHeader(gtx, f)
	s.updateAppMenu(gtx)
	s.updateWorkspace(gtx, f)
	confirmed := s.updateModals(gtx)
	s.updateKeys(gtx, f)
	s.notices.update(gtx, s, f)
	s.subagents.update(gtx, s, f)
	if s.parts.Request != nil && s.parts.Request.FocusReleased() {
		s.focus.request(s.restoreTarget())
	}
	return confirmed
}

func (s *Shell) shellEscape(gtx layout.Context) bool {
	owned := s.close.asking() || s.switching.asking() || s.panel.showingBuiltin() || s.menuOpen() && !s.panel.active() && !s.transcriptModal()
	return owned && readEscape(gtx)
}

func (s *Shell) menuOpen() bool { return s.menu.open || s.apps.open || s.band.folderOpen }

func (s *Shell) updateModals(gtx layout.Context) bool {
	escape := s.shellEscape(gtx)
	closing, asking, status := s.close.asking(), s.switching.asking(), s.panel.showingBuiltin()
	confirmed := s.updateClose(gtx, escape && closing)
	s.updateSwitch(gtx, escape && !closing)
	s.updateStatusPanel(gtx, escape && !closing && !asking)
	if escape && !closing && !asking && !status {
		s.dismissMenus()
	}
	s.sidebarEscape(gtx)
	return confirmed
}

func usableComposer(f frame) bool {
	return f.open != nil && f.endpoint.Phase == client.PhaseConnected
}

func textInputOwnerFocused(gtx layout.Context, target any) bool {
	owner, ok := target.(TextInputOwner)
	return ok && owner.TextInputFocused(gtx)
}

func (s *Shell) textInputFocused(gtx layout.Context) bool {
	return s.composerFocused(gtx) || s.sidebar.filterFocused(gtx) || s.palette.focused(gtx) || s.renameFocused(gtx) || s.panelTextInputFocused(gtx) || s.partTextInputFocused(gtx)
}

func (s *Shell) partTextInputFocused(gtx layout.Context) bool {
	return textInputOwnerFocused(gtx, s.parts.Transcript) || textInputOwnerFocused(gtx, s.parts.Request) || textInputOwnerFocused(gtx, s.parts.Composer)
}

func (s *Shell) panelTextInputFocused(gtx layout.Context) bool {
	if s.drawer.open && textInputOwnerFocused(gtx, s.drawer.panel) {
		return true
	}
	return s.panel.open && textInputOwnerFocused(gtx, s.panel.panel)
}

func (s *Shell) updateKeys(gtx layout.Context, f frame) {
	if s.updateGlobalShortcuts(gtx, f) {
		return
	}
	if s.anyModal() || s.textInputFocused(gtx) {
		return
	}
	for {
		e, ok := gtx.Event(key.Filter{Name: "?", Optional: key.ModShift})
		if !ok {
			return
		}
		if k, isKey := e.(key.Event); isKey && k.State == key.Press {
			s.openPanel(Route{Panel: helpRoute, Thread: s.open, Context: s.helpContext(gtx)}, nil)
			return
		}
	}
}

func (s *Shell) helpContext(gtx layout.Context) string {
	switch {
	case s.requestShowing():
		return contextRequest
	case s.parts.Transcript != nil && gtx.Focused(s.parts.Transcript.FocusTag()), s.open.Thread != "":
		return contextTranscript
	}
	return ""
}

func (s *Shell) composerFocused(gtx layout.Context) bool {
	return s.parts.Composer != nil && gtx.Focused(s.parts.Composer.FocusTag())
}

func (s *Shell) modal() bool {
	return s.panel.active() || s.drawerModal() || s.palette.open || s.switching.asking() || s.close.asking()
}

func (s *Shell) transcriptModal() bool {
	owner, ok := s.parts.Transcript.(ModalOwner)
	return ok && owner.ModalActive()
}

func (s *Shell) anyModal() bool {
	return s.modal() || s.transcriptModal()
}

func (s *Shell) updateWorkspace(gtx layout.Context, f frame) {
	if pressed(gtx, &s.skip, false) && s.parts.Transcript != nil {
		gtx.Execute(key.FocusCmd{Tag: s.parts.Transcript.FocusTag()})
	}
	if pressed(gtx, &s.start, s.panel.showing(newRoute)) {
		s.openPanel(Route{Panel: newRoute}, &s.start)
	}
	for id, c := range s.connects {
		if c.Clicked(gtx) {
			s.submit(state.Connect{Endpoint: id})
		}
	}
}

func (s *Shell) layoutColumns(gtx layout.Context, f frame) {
	size := gtx.Constraints.Max
	target := float32(1)
	if s.sidebar.collapsed {
		target = 0
	}
	s.sidebar.wideSlide.Set(target, f.still)
	progress := s.sidebar.wideSlide.Value(gtx, f.still)
	fullW := min(chrome.Dp(gtx, theme.Dp(s.sidebar.width)), size.X)
	w := s.drawerLayoutWidths(gtx, size.X, fullW, progress, f.still)
	s.apps.ground, s.apps.window = 0, size
	layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.sidebarColumn(gtx, f, w.sidebarFull, w.sidebarShown, size.Y)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.workspaceColumn(gtx, f)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.drawerColumn(gtx, f, w.drawerFull, w.drawerShown, size.Y)
		}),
	)
	if !s.sidebar.collapsed && progress >= 1 && w.sidebarShown > 0 {
		s.paintResizeEdge(gtx, f.palette, w.sidebarShown, size.Y)
	}
	if s.drawerDocked() && !s.drawer.slide.Active() && w.drawerShown > 0 {
		s.paintDrawerResizeEdge(gtx, f.palette, size.X-w.drawerShown, size.Y)
	}
}

func (s *Shell) sidebarColumn(gtx layout.Context, f frame, fullW, shownW, height int) layout.Dimensions {
	if shownW <= 0 {
		return layout.Dimensions{}
	}
	box := clip.Rect(image.Rect(0, 0, shownW, height)).Push(gtx.Ops)
	off := op.Offset(image.Pt(shownW-fullW, 0)).Push(gtx.Ops)
	navGtx := gtx
	navGtx.Constraints = layout.Exact(image.Pt(fullW, height))
	s.navigation(navGtx, f, height)
	off.Pop()
	box.Pop()
	return layout.Dimensions{Size: image.Pt(shownW, height)}
}

func (s *Shell) workspaceColumn(gtx layout.Context, f frame) layout.Dimensions {
	size := gtx.Constraints.Max
	headerGtx := gtx
	headerGtx.Constraints = layout.Constraints{Min: image.Pt(size.X, 0), Max: size}
	headerCall, header := chrome.Record(headerGtx, func(gtx layout.Context) layout.Dimensions { return s.header(gtx, f) })
	dockGtx := gtx
	dockGtx.Constraints = layout.Constraints{Max: image.Pt(size.X, max(0, size.Y-header.Size.Y-chrome.Dp(gtx, theme.IdleDockClearance)))}
	dockCall, dock := chrome.Record(dockGtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: f.theme, Edge: chrome.BarTop, Opaque: f.opaque}, func(gtx layout.Context) layout.Dimensions {
			return s.dockRegion(gtx, f, color.NRGBA{})
		})
	})
	headerCall.Add(gtx.Ops)
	surface := gtx
	surface.Constraints = layout.Exact(image.Pt(size.X, max(0, size.Y-header.Size.Y-dock.Size.Y)))
	func() {
		defer op.Offset(image.Pt(0, header.Size.Y)).Push(gtx.Ops).Pop()
		landmark(surface, transcriptLabel, f.palette.Canvas, func(gtx layout.Context) layout.Dimensions {
			return s.transcript(gtx, f)
		})
	}()
	chrome.Place(gtx, image.Pt(0, size.Y-dock.Size.Y), dockCall)
	return layout.Dimensions{Size: size}
}

func (s *Shell) layoutNarrow(gtx layout.Context, f frame) {
	size := gtx.Constraints.Max
	s.apps.ground, s.apps.window = 0, size
	headerGtx := gtx
	headerGtx.Constraints = layout.Constraints{Min: image.Pt(size.X, 0), Max: size}
	headerCall, header := chrome.Record(headerGtx, func(gtx layout.Context) layout.Dimensions { return s.header(gtx, f) })
	dockGtx := gtx
	dockGtx.Constraints = layout.Constraints{Max: image.Pt(size.X, max(0, size.Y-header.Size.Y-chrome.Dp(gtx, theme.IdleDockClearance)))}
	dockCall, dockDims := chrome.Record(dockGtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: f.theme, Edge: chrome.BarTop, Opaque: f.opaque}, func(gtx layout.Context) layout.Dimensions {
			return s.dockRegion(gtx, f, color.NRGBA{})
		})
	})
	headerCall.Add(gtx.Ops)
	bodyH := max(0, size.Y-header.Size.Y-dockDims.Size.Y)
	surfaceGtx := gtx
	surfaceGtx.Constraints = layout.Exact(image.Pt(size.X, bodyH))
	func() {
		defer op.Offset(image.Pt(0, header.Size.Y)).Push(gtx.Ops).Pop()
		landmark(surfaceGtx, transcriptLabel, f.palette.Canvas, func(gtx layout.Context) layout.Dimensions {
			return s.transcript(gtx, f)
		})
	}()
	chrome.Place(gtx, image.Pt(0, size.Y-dockDims.Size.Y), dockCall)
	s.layoutNarrowDrawer(gtx, f)
}

func (s *Shell) transcript(gtx layout.Context, f frame) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	call, _ := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return s.skipLink(gtx, f) })
	defer call.Add(gtx.Ops)
	if stalled(f.open) && f.open.HistoryID == "" {
		dims := s.workspaceText(gtx, f, workspaceNote{kicker: "THREAD NOT OPEN", title: textinput.Escaped(s.openTitle(f)) + " did not open"})
		dims.Size = gtx.Constraints.Constrain(dims.Size)
		return dims
	}
	if s.open.Thread != "" && s.parts.Transcript != nil {
		if !f.env.Modal {
			s.focus.drawn(gtx, s.parts.Transcript.FocusTag())
		}
		dims := s.parts.Transcript.Layout(gtx, f.env)
		dims.Size = gtx.Constraints.Constrain(dims.Size)
		return dims
	}
	dims := s.workspaceText(gtx, f, workspaceNote{kicker: "NO THREAD OPEN", title: "Pick a thread or start a new one", explanation: emptyExplanation(f), showMark: true, actions: func(gtx layout.Context) layout.Dimensions { return s.emptyActions(gtx, f) }})
	dims.Size = gtx.Constraints.Constrain(dims.Size)
	return dims
}

func (s *Shell) skipLink(gtx layout.Context, f frame) layout.Dimensions {
	if s.parts.Transcript == nil {
		return layout.Dimensions{}
	}
	gtx.Constraints.Min = image.Point{}
	if gtx.Focused(&s.skip) {
		return s.control(gtx, f.palette, button{click: &s.skip, label: skipLabel, variant: secondary})
	}
	s.focus.drawn(gtx, &s.skip)
	dims := s.skip.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(skipLabel).Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(chrome.Dp(gtx, theme.TargetMin), 1)}
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: skipLabel, Action: "activate"}, access.Actions{Click: &s.skip})
	return dims
}

type workspaceNote struct {
	kicker, title, explanation string
	showMark                   bool
	actions                    layout.Widget
}

const emptyMarkSize theme.Dp = 48

func (s *Shell) workspaceText(gtx layout.Context, f frame, n workspaceNote) layout.Dimensions {
	p := f.palette
	kicker := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.AccentText}
	heading := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle, Leading: theme.LeadingCardTitle, Tracking: theme.TrackingDisplay, Color: p.Text}
	note := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Dim}
	inline := logical(theme.Space6)
	return layout.Inset{Top: logical(theme.Space8), Left: inline, Right: inline}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.TranscriptMaxWidth))
		gtx.Constraints.Min.X = min(gtx.Constraints.Min.X, gtx.Constraints.Max.X)
		var children []layout.FlexChild
		if n.showMark {
			children = append(children,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return row(gtx, theme.Space3,
						func(gtx layout.Context) layout.Dimensions {
							return drawMark(gtx, s.shaper, f.theme, Mark{Size: emptyMarkSize, State: CandyIntact, Status: candyWordReady}, &s.emptyMark)
						},
						func(gtx layout.Context) layout.Dimensions {
							return chrome.PaintText(gtx, s.shaper, note, candyWordReady)
						},
					)
				}),
				layout.Rigid(layout.Spacer{Height: logical(theme.Space4)}.Layout),
			)
		}
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, kicker, n.kicker) }),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space3)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, heading, n.title) }),
		)
		if n.actions != nil {
			children = append(children,
				layout.Rigid(layout.Spacer{Height: logical(theme.Space4)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, note, n.explanation) }),
				layout.Rigid(layout.Spacer{Height: logical(theme.Space6)}.Layout),
				layout.Rigid(n.actions),
			)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func anyConnected(f frame) bool {
	for _, ep := range f.view.Endpoints() {
		if ep.Phase == client.PhaseConnected {
			return true
		}
	}
	return false
}

func emptyExplanation(f frame) string {
	if anyConnected(f) {
		return "Select a thread in the list to continue."
	}
	return "No endpoint has a live connection. Connect one to see its threads."
}

func (s *Shell) emptyActions(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	busy := s.panel.showing(newRoute)
	items := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{click: &s.start, label: startLabel, variant: s.startVariant(), hue: f.theme.Point(""), busy: busy, note: busyNote(busy)})
	}}
	if !anyConnected(f) {
		items = append(items, s.connectButtons(f)...)
	}
	return wrapRow(gtx, theme.Space3, items...)
}

func (s *Shell) startVariant() variant {
	if s.modal() {
		return secondary
	}
	return pointed
}

func (s *Shell) connectButtons(f frame) []layout.Widget {
	var items []layout.Widget
	for _, l := range f.lanes {
		ep := l.endpoint
		if !reconnectable(ep.Phase) && ep.Phase != client.PhaseIdle {
			continue
		}
		c, ok := s.connects[ep.ID]
		if !ok {
			c = new(widget.Clickable)
			s.connects[ep.ID] = c
		}
		label := connectLabel + " " + ep.Label
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, f.palette, button{click: c, label: label, variant: secondary})
		})
	}
	return items
}

func (s *Shell) dockRegion(gtx layout.Context, f frame, ground color.NRGBA) layout.Dimensions {
	return landmark(gtx, dockLabel, ground, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		budget := gtx.Constraints.Max.Y
		return s.dock.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions { return s.dockContent(gtx, f, budget) })
	})
}

func (s *Shell) dockContent(gtx layout.Context, f frame, budget int) layout.Dimensions {
	width := gtx.Constraints.Max.X
	padX := chrome.Dp(gtx, theme.Space6)
	if s.sidebar.narrow {
		padX = chrome.Dp(gtx, theme.Space4)
	}
	padTop := chrome.Dp(gtx, theme.Space3)
	padBottom := chrome.Dp(gtx, theme.Space4)
	laneW := min(max(0, width-2*padX), chrome.Dp(gtx, theme.TranscriptMaxWidth))
	laneX := (width - laneW) / 2
	laneMaxY := max(0, gtx.Constraints.Max.Y-padTop-padBottom)
	laneGtx := gtx
	laneGtx.Constraints = layout.Constraints{Min: image.Pt(laneW, 0), Max: image.Pt(laneW, laneMaxY)}
	noticesCall, notices := chrome.Record(laneGtx, func(gtx layout.Context) layout.Dimensions { return s.notices.layout(gtx, s, f) })
	subCall, sub := chrome.Record(laneGtx, func(gtx layout.Context) layout.Dimensions { return s.subagents.layout(gtx, s, f) })
	y := padTop
	chrome.Place(gtx, image.Pt(laneX, y), noticesCall)
	y += notices.Size.Y
	if sub.Size.Y > 0 {
		chrome.Place(gtx, image.Pt(laneX, y), subCall)
		y += sub.Size.Y + chrome.Dp(gtx, theme.Space2)
	}
	requestGtx := laneGtx
	requestGtx.Constraints.Max.Y = max(0, budget-y-padBottom)
	dockEnv := f.env
	dockEnv.Modal = s.anyModal()
	requestCall, request := chrome.Record(requestGtx, func(gtx layout.Context) layout.Dimensions { return s.layoutPart(gtx, dockEnv, s.parts.Request) })
	composerCall, composer := chrome.Record(laneGtx, func(gtx layout.Context) layout.Dimensions { return s.layoutPart(gtx, dockEnv, s.parts.Composer) })
	if s.parts.Composer != nil && !dockEnv.Modal {
		s.focus.drawn(gtx, s.parts.Composer.FocusTag())
	}
	if request.Size.Y > 0 {
		chrome.Place(gtx, image.Pt(laneX, y), requestCall)
		y += request.Size.Y
		if composer.Size.Y > 0 {
			y += chrome.Dp(gtx, theme.Space3)
		}
	}
	chrome.Place(gtx, image.Pt(laneX, y), composerCall)
	y += composer.Size.Y + padBottom
	return layout.Dimensions{Size: image.Pt(width, y)}
}

func (s *Shell) layoutPart(gtx layout.Context, env Env, w Widget) layout.Dimensions {
	if w == nil {
		return layout.Dimensions{}
	}
	return w.Layout(gtx, env)
}

func (s *Shell) control(gtx layout.Context, p theme.Palette, b button) layout.Dimensions {
	b.still = s.still
	s.focus.drawn(gtx, b.click)
	return drawButton(gtx, s.shaper, p, b)
}
