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
	if h.shell.modal() {
		t.Fatal("docked right inspection drawer must remain non-modal")
	}
	if !h.panels[changesRoute].env.Docked {
		t.Fatal("docked drawer did not set Env.Docked=true")
	}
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

func TestInspectionDrawerTransfersSeamlesslyAcrossDockThreshold(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	h.shell.OpenDrawer(terminalRoute)
	h.settle(v)
	if len(h.panels[terminalRoute].opened) != 1 || !h.panels[terminalRoute].env.Docked || h.shell.modal() {
		t.Fatalf("wide terminal drawer: opened=%d docked=%v modal=%v", len(h.panels[terminalRoute].opened), h.panels[terminalRoute].env.Docked, h.shell.modal())
	}

	h.size = image.Pt(int(theme.DrawerDockWidth)-20, 820)
	h.settle(v)
	if !h.shell.DrawerOpen() || !h.shell.modal() || h.panels[terminalRoute].env.Docked {
		t.Fatalf("narrow transfer: open=%v modal=%v docked=%v, want true, true, false", h.shell.DrawerOpen(), h.shell.modal(), h.panels[terminalRoute].env.Docked)
	}
	if len(h.panels[terminalRoute].opened) != 1 {
		t.Fatalf("crossing 1120dp downward re-opened terminal (%d opens), want 1", len(h.panels[terminalRoute].opened))
	}

	h.size = image.Pt(1280, 820)
	h.settle(v)
	if !h.shell.DrawerOpen() || h.shell.modal() || !h.panels[terminalRoute].env.Docked {
		t.Fatalf("wide transfer: open=%v modal=%v docked=%v, want true, false, true", h.shell.DrawerOpen(), h.shell.modal(), h.panels[terminalRoute].env.Docked)
	}
	if len(h.panels[terminalRoute].opened) != 1 {
		t.Fatalf("crossing 1120dp upward re-opened terminal (%d opens), want 1", len(h.panels[terminalRoute].opened))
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

	toggle, ok := h.button(drawerToggleLabel)
	if !ok || !strings.Contains(toggle.Desc.Description, "Terminal session active") {
		t.Fatalf("header trigger missing active terminal description: found=%v desc=%q", ok, toggle.Desc.Description)
	}

	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	tab, ok := h.button("Terminal")
	if !ok || !strings.Contains(tab.Desc.Description, "Terminal session active") {
		t.Fatalf("Terminal tab missing active indicator description: found=%v desc=%q", ok, tab.Desc.Description)
	}

	h.press(v, "?", key.ModShift)
	if len(h.panels[helpRoute].opened) != 0 {
		t.Fatal("typing ? while active drawer reports TextInputFocused opened Help")
	}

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
