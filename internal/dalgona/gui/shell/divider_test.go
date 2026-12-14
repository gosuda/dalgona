//go:build gui

package shell

import (
	"image"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDividerKeyboard(t *testing.T) {
	for _, drawer := range []bool{false, true} {
		h, v, _ := openDrawerHarness(t)
		h.ax = accesstest.New()
		name, minW, maxW, direction := "Sidebar width", 200, 420, 1
		saved := 0
		h.shell.sidebar.onChange = func(w int, _ bool) { saved = w }
		if drawer {
			h.shell.OpenDrawer(changesRoute)
			h.shell.drawer.onChange = func(w int) { saved = w }
			name, minW, maxW, direction = "Inspection drawer width", int(theme.DrawerMinWidth), h.size.X-272-int(theme.WorkspaceMinWidth), -1
		}
		h.settle(v)
		n := h.ax.Find(t, name, platform.RoleSeparator)
		h.ax.Request(t, n, platform.ActionFocus)
		h.frame(v)
		checkDividerRing(t, h, drawer)
		h.tab(v, 0)
		h.frame(v)
		h.tab(v, key.ModShift)
		h.frame(v)
		if h.ax.Tree.Snapshot().Focus() != n.ID {
			t.Fatalf("Tab traversal skipped %s", name)
		}
		check := func(k key.Name, mods key.Modifiers, want int) {
			t.Helper()
			h.press(v, k, mods)
			got := h.ax.Find(t, name, platform.RoleSeparator)
			x := want
			if drawer {
				x = h.size.X - want
			}
			if saved != want || got.Value != strconv.Itoa(want) || !got.Bounds.Overlaps(image.Rect(x, 0, x+1, h.size.Y)) || h.ax.Tree.Snapshot().Focus() != n.ID {
				t.Fatalf("%s %s: saved %d, node %+v, want width %d at %d", name, k, saved, got, want, x)
			}
		}
		check(key.NameHome, 0, minW)
		check(key.NameRightArrow, key.ModShift, minW+max(0, direction*32))
		check(key.NameLeftArrow, 0, minW+max(0, direction*32)-direction*8)
		check(key.NameEnd, 0, maxW)
	}
}

func checkDividerRing(t *testing.T, h *harness, drawer bool) {
	t.Helper()
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		if drawer {
			h.shell.paintDrawerResizeEdge(gtx, theme.Night.Palette(), 450, 200)
		} else {
			h.shell.paintResizeEdge(gtx, theme.Night.Palette(), 450, 200)
		}
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	for _, side := range []int{-1, 1} {
		var alpha uint8
		for dx := 5; dx < 20; dx++ {
			alpha = max(alpha, img.RGBAAt(450+side*dx, 100).A)
		}
		if alpha == 0 {
			t.Fatalf("no focus ring on side %d of divider", side)
		}
	}
}

func TestFocusedCollapseTooltip(t *testing.T) {
	h := newHarness(t)
	v := state.Snapshot{}.View()
	h.settle(v)
	h.router.Source().Execute(key.FocusCmd{Tag: &h.shell.sidebar.collapse})
	h.frame(v)
	if !h.shell.sidebar.collapseTip.Visible() {
		t.Fatal("focus did not show shortcut immediately")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.sidebar.collapseTip.Visible() {
		t.Fatal("Escape did not keep tooltip dismissed")
	}
}

func TestOpaqueDrawerScrim(t *testing.T) {
	h := newHarness(t)
	h.shell.sidebar.drawerOpen = true
	f := h.shell.prepare(Frame{Theme: theme.Night, View: state.Snapshot{}.View(), Still: true, Opaque: true})
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.layoutNarrowDrawer(gtx, f)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if a := img.RGBAAt(img.Bounds().Max.X-1, 10).A; a != 255 {
		t.Fatalf("reduced transparency scrim alpha %d", a)
	}
}

func TestMinimumDividerKeys(t *testing.T) {
	h, v, _ := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	n := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	h.ax.Request(t, n, platform.ActionFocus)
	h.frame(v)
	h.press(v, key.NameHome, 0)
	check := func(name key.Name, mods key.Modifiers, want int) {
		t.Helper()
		h.press(v, name, mods)
		node := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
		if h.region(navigationLabel).Dx() != want || node.Value != strconv.Itoa(want) || h.shell.sidebar.width != want {
			t.Fatalf("%s: visible %d, reported %s, saved %d, want %d", name, h.region(navigationLabel).Dx(), node.Value, h.shell.sidebar.width, want)
		}
		if want == 280 && !strings.Contains(node.Description, "maximum") {
			t.Fatalf("missing maximum at dock limit: %s", node.Description)
		}
	}
	check(key.NameRightArrow, key.ModShift, 232)
	check(key.NameEnd, 0, 280)
	check(key.NameRightArrow, key.ModShift, 280)
	check(key.NameLeftArrow, 0, 272)
	h.size.X = int(theme.WindowMinWidth)
	h.settle(v)
	h.press(v, key.NameEnd, 0)
	h.press(v, key.NameRightArrow, key.ModShift)
	for _, node := range h.ax.Nodes {
		if node.Role == platform.RoleSeparator {
			t.Fatalf("overlay exposed a resizable pane: %+v", node)
		}
	}
	if h.shell.sidebar.width != 272 {
		t.Fatal("hidden divider changed the saved width")
	}
}

func TestHoverTooltipLeavesEscapeForDialog(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	h.shell.Closing(v, CloseScope{})
	h.settle(v)
	var tip chrome.Tooltip
	draw := func() {
		gtx := h.shell.withWindowCommands(layout.Context{Ops: new(op.Ops), Now: h.now, Metric: h.metric, Constraints: layout.Exact(h.size), Source: h.router.Source()})
		tip.Layout(gtx, chrome.TooltipSpec{Text: "Shortcut", Hovered: true, Shaper: h.shell.shaper, Palette: h.theme.Palette()}, layout.Spacer{}.Layout)
		h.shell.updateModals(gtx)
		h.router.Frame(gtx.Ops)
	}
	draw()
	h.now = h.now.Add(chrome.TooltipDelay)
	draw()
	if !tip.Visible() || !h.shell.close.asking() {
		t.Fatal("expected a visible hint over an open dialog")
	}
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	draw()
	if h.shell.close.asking() {
		t.Fatal("hover tooltip took Escape from the close dialog")
	}
}

func TestLinuxDefaultTransparency(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux appearance")
	}
	opaque, err := platform.ReducedTransparency(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.shell.sidebar.drawerOpen = true
	f := h.shell.prepare(Frame{Theme: theme.Night, View: state.Snapshot{}.View(), Still: true, Opaque: opaque})
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.layoutNarrowDrawer(gtx, f)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if a := img.RGBAAt(img.Bounds().Max.X-1, 10).A; a != 204 {
		t.Fatalf("default Linux scrim alpha %d, want 204", a)
	}
}
