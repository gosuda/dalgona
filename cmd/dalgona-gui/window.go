//go:build gui

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"sync"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	gmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform/desktop"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	appTitle        = "dalgona"
	intentQueue     = 64
	activationQueue = 4
	maxFrameExtent  = 32768
)

var errWindowClosed = errors.New("the window closed before the dialog finished; open the dialog again")

type window struct {
	app         *application
	id          state.WindowID
	w           *app.Window
	ctx         context.Context
	cancel      context.CancelFunc
	native      *desktop.Window
	tree        *platform.AccessibilityTree
	semantics   access.Frame
	frame       *shell.Shell
	composer    *composer.Dock
	transcript  *transcript.Transcript
	panels      *panel.Panels
	terminal    windowTerminals
	files       windowFiles
	dialogs     *dialogRouter
	activations chan state.ThreadKey
	title       string
	focused     bool
	pxPerDp     float32
	windowFrame state.WindowFrame
	runUI       func(func())
	ops         op.Ops
}

type windowTerminals interface {
	AttachedSession() (terminalID string, thread state.ThreadKey, ok bool)
	CloseSessions()
}

type windowFiles interface {
	Close()
}

func newWindow(a *application, id state.WindowID) (*window, error) {
	return newWindowWithFrame(a, id, state.WindowFrame{})
}

func newWindowWithFrame(a *application, id state.WindowID, frame state.WindowFrame) (*window, error) {
	w := new(app.Window)
	ctx, cancel := context.WithCancel(a.ctx)
	restored := sanitizeWindowFrame(frame, a.displayBounds())
	win := &window{
		app: a, id: id, w: w, ctx: ctx, cancel: cancel,
		activations: make(chan state.ThreadKey, activationQueue), title: appTitle,
		pxPerDp: 1, windowFrame: restored,
	}
	win.tree = platform.NewAccessibilityTree(intentQueue, w.Invalidate)
	win.native = desktop.New(w, win.tree)
	win.dialogs = &dialogRouter{native: win.native, done: ctx.Done()}
	if err := win.build(); err != nil {
		cancel()
		return nil, err
	}
	w.Option(windowOptions(appTitle, restored)...)
	return win, nil
}

func windowOptions(title string, frame state.WindowFrame) []app.Option {
	opts := []app.Option{
		app.Title(title),
		app.Size(unit.Dp(frame.Width), unit.Dp(frame.Height)),
		app.MinSize(unit.Dp(theme.WindowMinWidth), unit.Dp(theme.WindowMinHeight)),
	}
	if frame.Maximized {
		opts = append(opts, app.Maximized.Option())
	}
	return opts
}

func inFrameExtent(n int) bool {
	return -maxFrameExtent <= n && n <= maxFrameExtent
}

func sanitizeWindowFrame(frame state.WindowFrame, displays []image.Rectangle) state.WindowFrame {
	if frame.Width <= 0 || frame.Height <= 0 || !inFrameExtent(frame.Width) || !inFrameExtent(frame.Height) {
		frame.Width = int(theme.WindowDefaultWidth)
		frame.Height = int(theme.WindowDefaultHeight)
	}
	if !inFrameExtent(frame.X) || !inFrameExtent(frame.Y) {
		frame.X, frame.Y, frame.Placed = 0, 0, false
	}
	frame.Width = max(frame.Width, int(theme.WindowMinWidth))
	frame.Height = max(frame.Height, int(theme.WindowMinHeight))
	if len(displays) > 0 {
		return clampFrameToDisplays(frame, displays)
	}
	return frame
}

func clampFrameToDisplays(frame state.WindowFrame, displays []image.Rectangle) state.WindowFrame {
	area, ok := targetDisplayArea(frame, displays)
	if !ok {
		return frame
	}
	maxW := max(area.Dx(), int(theme.WindowMinWidth))
	maxH := max(area.Dy(), int(theme.WindowMinHeight))
	frame.Width = min(frame.Width, maxW)
	frame.Height = min(frame.Height, maxH)
	if frame.Placed {
		frame.X = min(max(frame.X, area.Min.X), max(area.Min.X, area.Max.X-frame.Width))
		frame.Y = min(max(frame.Y, area.Min.Y), max(area.Min.Y, area.Max.Y-frame.Height))
	}
	return frame
}

func targetDisplayArea(frame state.WindowFrame, displays []image.Rectangle) (image.Rectangle, bool) {
	var bestOverlap image.Rectangle
	bestArea := 0
	var nearest image.Rectangle
	bestDist := int64(math.MaxInt64)
	winRect := image.Rect(frame.X, frame.Y, frame.X+frame.Width, frame.Y+frame.Height)
	for _, d := range displays {
		if d.Empty() {
			continue
		}
		if !frame.Placed {
			return d, true
		}
		if overlap := d.Intersect(winRect); !overlap.Empty() {
			if area := overlap.Dx() * overlap.Dy(); area > bestArea {
				bestArea = area
				bestOverlap = d
			}
		}
		if dist := rectDistanceSq(winRect, d); dist < bestDist {
			bestDist = dist
			nearest = d
		}
	}
	if bestArea > 0 {
		return bestOverlap, true
	}
	return nearest, !nearest.Empty()
}

func rectDistanceSq(a, b image.Rectangle) int64 {
	dx := int64(0)
	if a.Max.X <= b.Min.X {
		dx = int64(b.Min.X - a.Max.X)
	} else if b.Max.X <= a.Min.X {
		dx = int64(a.Min.X - b.Max.X)
	}
	dy := int64(0)
	if a.Max.Y <= b.Min.Y {
		dy = int64(b.Min.Y - a.Max.Y)
	} else if b.Max.Y <= a.Min.Y {
		dy = int64(a.Min.Y - b.Max.Y)
	}
	return dx*dx + dy*dy
}

func (win *window) build() error {
	shaper, err := platform.NewShaper()
	if err != nil {
		return fmt.Errorf("load bundled fonts: %w", err)
	}
	mathFont, mathText, err := loadMath()
	if err != nil {
		return err
	}
	fonts, err := bundledFigureFonts()
	if err != nil {
		return err
	}
	figureText, err := figure.NewTextFaces(fonts)
	if err != nil {
		return fmt.Errorf("parse the bundled figure faces: %w", err)
	}
	dock, err := composer.New(composer.Host{
		PickImages: win.dialogs.images, Generation: win.native.Generation, Wake: win.w.Invalidate, Figures: win.app.figures,
	})
	if err != nil {
		return fmt.Errorf("create the composer: %w", err)
	}
	win.composer = dock
	win.panels = panel.New(win.app.attention.Row(), win.dialogs)
	views := transcript.New(transcript.Deps{
		Figures: win.app.figures, Math: mathFont, MathText: mathText, FigureText: figureText,
		Save: win.dialogs.choose, OpenLink: win.openLink, Wake: win.w.Invalidate, CopyImage: win.native.ImageClipboard,
	})
	win.transcript = views
	managed := manage.New(win.app.hub)
	win.terminal = managed.Terminal
	win.files = managed.Files
	win.frame = shell.New(shell.Config{
		Shaper: shaper, Window: win.id, Submit: win.app.owner.Submit, Announce: win.tree.Announce,
		Clipboard: win.native.Clipboard, Wake: win.w.Invalidate, NewWindow: win.app.newWindow, CloseWindow: win.requestClose,
		SidebarWidth: win.windowFrame.SidebarWidth, SidebarCollapsed: win.windowFrame.SidebarCollapsed, OnSidebarChange: win.persistSidebar,
		DrawerWidth: win.windowFrame.DrawerWidth, OnDrawerChange: win.persistDrawer,
		Parts: shell.Parts{
			Transcript: views, Composer: dock, Request: decision.NewDock(),
			Panels: panelRoutes(win.panels, managed), Settlers: []shell.Settler{win.panels},
		},
	})
	return nil
}

func loadMath() (*gmath.Font, gmath.TextFace, error) {
	data, err := platform.MathFontData()
	if err != nil {
		return nil, nil, fmt.Errorf("load the bundled math font: %w", err)
	}
	font, err := gmath.ParseFont(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse the bundled math font: %w", err)
	}
	text, err := gmath.NewTextFont(platform.MathTextFaceData()...)
	if err != nil {
		return nil, nil, fmt.Errorf("parse the bundled math text faces: %w", err)
	}
	return font, text, nil
}

func panelRoutes(p *panel.Panels, m *manage.Panels) map[string]shell.Panel {
	routes := map[string]shell.Panel{
		"remote": m.Endpoints, "runner": m.Runner, "mcp": m.Servers, "files": m.Files, "terminal": m.Terminal,
		"doctor": m.Diagnostics, "failures": m.Failures, "rename": m.Rename, "archive": m.Archive, "archived": m.Archived,
		"changes": panel.NewChanges(),
	}
	for _, name := range []string{"help", "model", "settings", "login", "resume", "new", "compact", "fork", "tree", "revert", "advisor", "mail", "review"} {
		routes[name] = p
	}
	return routes
}

func (win *window) openLink(u string) error { return platform.OpenLink(win.ctx, u) }

func (win *window) loop() error {
	defer win.closeSessions()
	defer win.composer.Close()
	defer win.transcript.Close()
	for {
		if done, err := win.handle(win.w.Event()); done {
			return err
		}
	}
}

func (win *window) closeSessions() {
	if win.terminal != nil {
		win.terminal.CloseSessions()
	}
	if win.files != nil {
		win.files.Close()
	}
}

func (win *window) handle(e event.Event) (bool, error) {
	if err := win.native.HandleEvent(win.ctx, e); err != nil {
		slog.Warn("desktop integration", "window", win.id, "error", err)
	}
	switch e := e.(type) {
	case app.DestroyEvent:
		return true, e.Err
	case app.ViewEvent:
		win.dialogs.deliver(desktop.DialogOutcome{Err: desktop.ErrNoView}, win.panels)
	case app.ConfigEvent:
		win.configureWindow(e.Config)
	case *app.ClosingEvent:
		if win.closing() {
			e.Abort()
			win.w.Invalidate()
		}
	case app.FrameEvent:
		win.draw(e)
	}
	return false, nil
}

func (win *window) configureWindow(cfg app.Config) {
	win.persistFrame(cfg)
	win.configure(cfg.Focused)
}

func (win *window) configure(focused bool) {
	if focused && !win.focused && win.app != nil {
		win.app.appearanceChanged()
		if win.app.attention != nil {
			win.app.attention.Refresh()
		}
	}
	win.focused = focused
	if win.app != nil {
		win.app.observe(win)
	}
}

func (win *window) persistFrame(cfg app.Config) {
	if win.app == nil || win.app.owner == nil {
		return
	}
	next := win.nextWindowFrame(cfg)
	if next == win.windowFrame || next.Width <= 0 || next.Height <= 0 {
		return
	}
	win.windowFrame = next
	win.app.owner.Submit(state.PlaceWindow{Window: win.id, Frame: next})
}

func (win *window) persistSidebar(width int, collapsed bool) {
	if win.app == nil || win.app.owner == nil {
		return
	}
	next := win.windowFrame
	next.SidebarWidth = width
	next.SidebarCollapsed = collapsed
	if next == win.windowFrame || next.Width <= 0 || next.Height <= 0 {
		return
	}
	win.windowFrame = next
	win.app.owner.Submit(state.PlaceWindow{Window: win.id, Frame: next})
}

func (win *window) persistDrawer(width int) {
	if win.app == nil || win.app.owner == nil {
		return
	}
	next := win.windowFrame
	next.DrawerWidth = width
	if next == win.windowFrame || next.Width <= 0 || next.Height <= 0 {
		return
	}
	win.windowFrame = next
	win.app.owner.Submit(state.PlaceWindow{Window: win.id, Frame: next})
}

func (win *window) nextWindowFrame(cfg app.Config) state.WindowFrame {
	next := win.windowFrame
	w, h := clampedFrameSize(cfg.Size, win.pxPerDp)
	switch cfg.Mode {
	case app.Windowed:
		next.Maximized = false
		applyFrameSize(&next, w, h, true)
	case app.Maximized:
		next.Maximized = true
		applyFrameSize(&next, w, h, false)
	case app.Minimized, app.Fullscreen:
	}
	return next
}

func applyFrameSize(frame *state.WindowFrame, w, h int, overwrite bool) {
	if w <= 0 || h <= 0 {
		return
	}
	if overwrite || frame.Width <= 0 || frame.Height <= 0 {
		frame.Width, frame.Height = w, h
	}
}

func clampedFrameSize(size image.Point, scale float32) (int, int) {
	if size.X <= 0 || size.Y <= 0 {
		return 0, 0
	}
	if scale <= 0 {
		scale = 1
	}
	w := int(math.Round(float64(size.X) / float64(scale)))
	h := int(math.Round(float64(size.Y) / float64(scale)))
	return min(max(w, int(theme.WindowMinWidth)), maxFrameExtent), min(max(h, int(theme.WindowMinHeight)), maxFrameExtent)
}

func (win *window) closing() bool {
	return win.frame.Closing(win.app.view(), win.app.closeScope(win.id))
}

func (win *window) requestClose() {
	if win.closing() {
		win.w.Invalidate()
		return
	}
	win.w.Perform(system.ActionClose)
}

func (win *window) activate(key state.ThreadKey) {
	select {
	case win.activations <- key:
	default:
	}
	win.w.Invalidate()
}

func (win *window) drainActivations() {
	for {
		select {
		case key := <-win.activations:
			win.frame.Show(key)
			win.w.Perform(system.ActionRaise)
		default:
			return
		}
	}
}

func (win *window) drainDrops() {
	for {
		select {
		case drop := <-win.native.Drops():
			win.composer.Drop(drop.Window, drop.Files, drop.Err)
		default:
			return
		}
	}
}

func (win *window) shellFrame(v *state.View, l look) shell.Frame {
	return shell.Frame{Theme: win.app.themeFor(v, win, l), View: v, Still: l.still, Inactive: !win.focused}
}

func (win *window) semanticsActive() bool {
	return win.app != nil && win.app.accessibilityActive()
}

func (win *window) draw(e app.FrameEvent) {
	if e.Metric.PxPerDp > 0 {
		win.pxPerDp = e.Metric.PxPerDp
	}
	win.drainActivations()
	win.dialogs.drain(win.panels)
	win.drainDrops()
	v := win.app.view()
	l := win.app.look()
	fr := win.shellFrame(v, l)
	gtx := app.NewContext(&win.ops, e)
	collectSemantics := win.semanticsActive()
	if collectSemantics {
		gtx = win.semantics.Begin(gtx, win.tree, image.Rectangle{Max: e.Size})
	}
	confirmed := win.frame.Layout(gtx, fr)
	e.Frame(gtx.Ops)
	if collectSemantics {
		win.publishSemantics(gtx)
	}
	win.app.observe(win)
	if title := win.frame.WindowTitle(fr); title != win.title {
		win.title = title
		win.w.Option(app.Title(title))
	}
	if confirmed {
		win.w.Perform(system.ActionClose)
	}
}

func (win *window) publishSemantics(gtx layout.Context) {
	var focused event.Tag
	run := win.runUI
	if run == nil && win.w != nil {
		run = win.w.Run
	}
	if run != nil {
		run(func() { focused = win.semantics.Focus(gtx) })
	} else {
		focused = win.semantics.Focus(gtx)
	}
	if err := win.semantics.Publish(gtx, win.tree, focused); err != nil {
		slog.Error("publish window accessibility", "window", win.id, "error", err)
	}
}

type dialogOwner uint8

const (
	noDialog dialogOwner = iota
	chooserDialog
	panelDialog
)

type dialogRouter struct {
	native  *desktop.Window
	done    <-chan struct{}
	mu      sync.Mutex
	owner   dialogOwner
	waiting chan desktop.DialogOutcome
}

func (d *dialogRouter) ShowDialog(req platform.DialogRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open(req, panelDialog, nil)
}

func (d *dialogRouter) open(req platform.DialogRequest, owner dialogOwner, wait chan desktop.DialogOutcome) error {
	if d.owner != noDialog {
		return desktop.ErrDialogOpen
	}
	if err := d.native.ShowDialog(req); err != nil {
		return err
	}
	d.owner, d.waiting = owner, wait
	return nil
}

func (d *dialogRouter) choose(ctx context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
	wait := make(chan desktop.DialogOutcome, 1)
	d.mu.Lock()
	err := d.open(req, chooserDialog, wait)
	d.mu.Unlock()
	if err != nil {
		return platform.DialogResult{}, err
	}
	select {
	case <-ctx.Done():
		return platform.DialogResult{}, ctx.Err()
	case <-d.done:
		return platform.DialogResult{}, errWindowClosed
	case out := <-wait:
		return out.Result, out.Err
	}
}

func (d *dialogRouter) images(ctx context.Context) ([]string, error) {
	req := platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Attach images", Filters: []platform.FileFilter{{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif"}}}}
	result, err := d.choose(ctx, req)
	return result.Files, err
}

func (d *dialogRouter) drain(panels *panel.Panels) {
	for {
		select {
		case out := <-d.native.DialogOutcomes():
			if out.Window == d.native.Generation() {
				d.deliver(out, panels)
			}
		default:
			return
		}
	}
}

func (d *dialogRouter) take() (dialogOwner, chan desktop.DialogOutcome) {
	d.mu.Lock()
	defer d.mu.Unlock()
	owner, wait := d.owner, d.waiting
	d.owner, d.waiting = noDialog, nil
	return owner, wait
}

func (d *dialogRouter) deliver(out desktop.DialogOutcome, panels *panel.Panels) {
	switch owner, wait := d.take(); owner {
	case chooserDialog:
		wait <- out
	case panelDialog:
		panels.FolderChosen(out.Result, out.Err)
	case noDialog:
	}
}
