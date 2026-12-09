//go:build gui

package shell

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type richDrawerPanel struct {
	panelPart
	activeSession bool
	inputFocused  bool
	blockLeave    bool
	leaveRoutes   []Route
}

func (p *richDrawerPanel) ActiveSession() bool { return p.activeSession }

func (p *richDrawerPanel) TextInputFocused(layout.Context) bool { return p.inputFocused }

func (p *richDrawerPanel) RequestLeave(next Route) bool {
	p.leaveRoutes = append(p.leaveRoutes, next)
	return p.blockLeave
}

type quotingComposer struct {
	focusPart
	quotes []string
}

func (q *quotingComposer) InsertQuote(snippet string) {
	q.quotes = append(q.quotes, snippet)
}

func openDrawerHarness(t *testing.T) (*harness, *state.View, state.ThreadKey) {
	t.Helper()
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)
	return h, v, key0
}

func assertDockedDrawerGeometry(t *testing.T, h *harness) {
	t.Helper()
	drawerRect := h.region(drawerLabel)
	transcriptRect := h.region(transcriptLabel)
	if drawerRect.Dx() != int(theme.DrawerDefaultWidth) {
		t.Fatalf("docked drawer width = %d, want %d", drawerRect.Dx(), int(theme.DrawerDefaultWidth))
	}
	if transcriptRect.Dx() < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace width = %d, want >= %d", transcriptRect.Dx(), int(theme.WorkspaceMinWidth))
	}
	if transcriptRect.Max.X > drawerRect.Min.X {
		t.Fatalf("workspace %v overlaps right drawer %v", transcriptRect, drawerRect)
	}
}

func TestInspectionDrawerStartsClosedAndDocksNonModallyOnWideWindow(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	if h.shell.DrawerOpen() || h.shell.DrawerWidth() != int(theme.DrawerDefaultWidth) {
		t.Fatalf("startup drawer = (open=%v, w=%d), want (false, %d)", h.shell.DrawerOpen(), h.shell.DrawerWidth(), int(theme.DrawerDefaultWidth))
	}
	h.press(v, "D", key.ModShortcut|key.ModShift)
	h.settle(v)
	if !h.shell.DrawerOpen() || h.shell.DrawerTab() != changesRoute {
		t.Fatalf("after Cmd/Ctrl+Shift+D: open=%v tab=%q, want true and %q", h.shell.DrawerOpen(), h.shell.DrawerTab(), changesRoute)
	}
	if h.shell.modal() || !h.panels[changesRoute].env.Docked {
		t.Fatalf("docked state = (modal=%v, docked=%v), want (false, true)", h.shell.modal(), h.panels[changesRoute].env.Docked)
	}
	assertDockedDrawerGeometry(t, h)
	h.focus(v, h.composer.FocusTag())
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("composer could not take focus while right drawer is docked")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.DrawerOpen() {
		t.Fatal("Escape did not collapse docked right drawer")
	}
}

func TestInspectionDrawerSlideAnimatesThenSettlesToZeroIdleFrames(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	h.moving = true
	h.settle(v)
	h.press(v, "D", key.ModShortcut|key.ModShift)
	if !h.woke {
		t.Fatal("opening docked drawer with motion enabled did not schedule slide frames")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "settled open right drawer")

	h.press(v, "D", key.ModShortcut|key.ModShift)
	if !h.woke {
		t.Fatal("closing docked drawer with motion enabled did not schedule slide frames")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "settled closed right drawer")

	h.click(v, drawerToggleLabel)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	if !h.shell.DrawerOpen() {
		t.Fatal("header Inspect toggle button did not open drawer")
	}
	assertQuiescentFrames(t, h, v, "clicked open right drawer")

	h.click(v, drawerHideLabel)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	if h.shell.DrawerOpen() {
		t.Fatal("drawer Hide button did not close drawer")
	}
	assertQuiescentFrames(t, h, v, "clicked closed right drawer")
}

func TestInspectionDrawerResizeClampsAndPreservesWorkspaceMinWidth(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	var persisted int
	h.shell.drawer.onChange = func(w int) { persisted = w }
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)

	leftX := float32(h.size.X - int(theme.DrawerDefaultWidth))
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX-400, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX-400, 200)})
	h.frame(v)

	maxRoom := h.size.X - int(sidebarDefaultWidth) - int(theme.WorkspaceMinWidth)
	if h.shell.DrawerWidth() != maxRoom || persisted != maxRoom {
		t.Fatalf("left drag clamped width = (%d, persisted %d), want %d", h.shell.DrawerWidth(), persisted, maxRoom)
	}
	if ws := h.region(transcriptLabel).Dx(); ws < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace shrank to %d, want >= %d", ws, int(theme.WorkspaceMinWidth))
	}

	leftX = float32(h.size.X - maxRoom)
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX+500, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX+500, 200)})
	h.frame(v)
	if h.shell.DrawerWidth() != int(theme.DrawerMinWidth) || persisted != int(theme.DrawerMinWidth) {
		t.Fatalf("right drag clamped width = (%d, persisted %d), want %d", h.shell.DrawerWidth(), persisted, int(theme.DrawerMinWidth))
	}
}

func assertTerminalTransferState(t *testing.T, h *harness, phase string, wantModal, wantDocked bool) {
	t.Helper()
	gotOpen := h.shell.DrawerOpen()
	gotModal := h.shell.modal()
	gotDocked := h.panels[terminalRoute].env.Docked
	if !gotOpen || gotModal != wantModal || gotDocked != wantDocked {
		t.Fatalf("%s: open=%v modal=%v docked=%v, want true, %v, %v", phase, gotOpen, gotModal, gotDocked, wantModal, wantDocked)
	}
	if opens := len(h.panels[terminalRoute].opened); opens != 1 {
		t.Fatalf("%s: terminal Opened called %d times, want 1", phase, opens)
	}
}

func TestInspectionDrawerTransfersSeamlesslyAcrossDockThreshold(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	h.shell.OpenDrawer(terminalRoute)
	h.settle(v)
	assertTerminalTransferState(t, h, "wide open", false, true)

	h.size = image.Pt(int(theme.DrawerDockWidth)-20, 820)
	h.settle(v)
	assertTerminalTransferState(t, h, "narrow transfer", true, false)

	h.size = image.Pt(1280, 820)
	h.settle(v)
	assertTerminalTransferState(t, h, "wide transfer", false, true)
}

func assertButtonDescription(t *testing.T, h *harness, label, substr string) {
	t.Helper()
	btn, ok := h.button(label)
	if !ok || !strings.Contains(btn.Desc.Description, substr) {
		t.Fatalf("%s button missing %q: found=%v desc=%q", label, substr, ok, btn.Desc.Description)
	}
}

func assertDrawerLeaveGuard(t *testing.T, h *harness, v *state.View, filesPanel *richDrawerPanel) {
	t.Helper()
	h.click(v, "Changes")
	if h.shell.DrawerTab() != filesRoute || len(filesPanel.leaveRoutes) != 1 || filesPanel.leaveRoutes[0].Panel != changesRoute {
		t.Fatalf("dirty LeaveGuard did not intercept tab switch: tab=%q routes=%+v", h.shell.DrawerTab(), filesPanel.leaveRoutes)
	}
	h.click(v, drawerHideLabel)
	if !h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 2 || filesPanel.leaveRoutes[1].Panel != "" {
		t.Fatalf("dirty LeaveGuard did not intercept drawer hide: open=%v routes=%+v", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}
	filesPanel.blockLeave = false
	h.click(v, "Changes")
	h.settle(v)
	if h.shell.DrawerTab() != changesRoute {
		t.Fatalf("clean tab switch landed on %q, want %q", h.shell.DrawerTab(), changesRoute)
	}
}

func assertQuoteIntoComposer(t *testing.T, h *harness, v *state.View, composer *quotingComposer) {
	t.Helper()
	h.panels[changesRoute].env.Quote("```diff\n+ok\n```")
	h.settle(v)
	if len(composer.quotes) != 1 || composer.quotes[0] != "```diff\n+ok\n```" {
		t.Fatalf("composer quotes = %+v", composer.quotes)
	}
	if !h.focused(composer.FocusTag()) {
		t.Fatal("Env.Quote did not focus composer")
	}
	if !h.has("Quoted diff in composer.") {
		t.Fatalf("Env.Quote did not show transient notice: %v", h.labels())
	}
}

func TestInspectionDrawerSessionIndicatorLeaveGuardTextInputAndQuote(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	termPanel := &richDrawerPanel{panelPart: panelPart{name: terminalRoute}, activeSession: true}
	filesPanel := &richDrawerPanel{panelPart: panelPart{name: filesRoute}, inputFocused: true, blockLeave: true}
	composer := &quotingComposer{focusPart: focusPart{label: "fake composer", height: 80}}
	h.shell.parts.Panels[terminalRoute] = termPanel
	h.shell.parts.Panels[filesRoute] = filesPanel
	h.shell.parts.Composer = composer
	h.settle(v)

	assertButtonDescription(t, h, drawerToggleLabel, "Terminal session active")
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	assertButtonDescription(t, h, "Terminal", "Terminal session active")

	h.press(v, "?", key.ModShift)
	if len(h.panels[helpRoute].opened) != 0 {
		t.Fatal("typing ? while active drawer reports TextInputFocused opened Help")
	}
	assertDrawerLeaveGuard(t, h, v, filesPanel)
	assertQuoteIntoComposer(t, h, v, composer)
}

func TestInspectionDrawerClampsSidebarWidthWithoutClippingLeftEdge(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	h.size = image.Pt(int(theme.DrawerDockWidth), 820)
	h.shell.sidebar.width = 320
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)

	nav := h.region(navigationLabel)
	if nav.Dx() > 280 || nav.Min.X < 0 {
		t.Fatalf("clamped sidebar rect = %v, want Min.X >= 0 and width <= 280", nav)
	}
	for _, label := range []string{startLabel, "Thread 0"} {
		btn, ok := h.button(label)
		if !ok {
			t.Fatalf("sidebar control %q missing at 1120dp", label)
		}
		if btn.Desc.Bounds.Min.X <= 0 {
			t.Fatalf("sidebar control %q clipped past left inset: bounds=%v", label, btn.Desc.Bounds)
		}
	}
	if ws := h.region(transcriptLabel).Dx(); ws < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace width = %d, want >= %d", ws, int(theme.WorkspaceMinWidth))
	}
}

func TestInspectionDrawerSyncsThreadOnSwitch(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	key1 := state.ThreadKey{Endpoint: local, Thread: "thread-1"}
	filesPanel := &richDrawerPanel{panelPart: panelPart{name: filesRoute}}
	h.shell.parts.Panels[filesRoute] = filesPanel

	snap := connectedView(manyRows(2)...)
	snap.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), openThread(key1, "Thread 1")}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)

	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	if len(filesPanel.opened) != 1 || filesPanel.opened[0].Thread != key0 {
		t.Fatalf("initial Files opens = %+v, want thread %v", filesPanel.opened, key0)
	}

	h.click(v, "Thread 1")
	h.settle(v)
	if h.shell.drawer.route.Thread != key1 {
		t.Fatalf("drawer route thread after switch = %v, want %v", h.shell.drawer.route.Thread, key1)
	}
	if len(filesPanel.opened) != 2 || filesPanel.opened[1] != (Route{Panel: filesRoute, Thread: key1}) {
		t.Fatalf("Files opens after switch = %+v, want second open on %v", filesPanel.opened, key1)
	}
}

func TestInspectionDrawerClearMissingRespectsLeaveGuard(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	key1 := state.ThreadKey{Endpoint: local, Thread: "thread-1"}
	filesPanel := &richDrawerPanel{panelPart: panelPart{name: filesRoute}}
	h.shell.parts.Panels[filesRoute] = filesPanel

	snap := connectedView(manyRows(2)...)
	snap.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), openThread(key1, "Thread 1")}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 1")
	h.settle(v)
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)

	gone1 := openThread(key1, "Thread 1")
	gone1.Missing = true
	cleanMissing := connectedView(manyRows(1)...)
	cleanMissing.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), gone1}
	h.settle(cleanMissing.View())
	if h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 1 || filesPanel.leaveRoutes[0] != (Route{}) {
		t.Fatalf("clean clearMissing = (open=%v, leaves=%+v), want closed after one guard", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}

	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	filesPanel.blockLeave = true
	gone0 := openThread(key0, "Thread 0")
	gone0.Missing = true
	dirtyMissing := connectedView(manyRows(2)...)
	dirtyMissing.Threads = []*state.ThreadView{gone0, openThread(key1, "Thread 1")}
	h.settle(dirtyMissing.View())
	if !h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 2 || filesPanel.leaveRoutes[1] != (Route{}) {
		t.Fatalf("dirty clearMissing = (open=%v, leaves=%+v), want open after guard", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}
}
