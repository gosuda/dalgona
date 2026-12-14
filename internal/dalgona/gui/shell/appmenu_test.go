//go:build gui

package shell

import (
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	keysEntry        = "Keyboard shortcuts"
	settingsEntry    = "Settings"
	diagnosticsEntry = "Diagnostics"
	newWindowEntry   = "New window"
	closeWindowEntry = "Close window"
	needsThreadText  = "Open a thread first"
)

var paletteDestinations = []struct{ label, panel string }{
	{"Model", "model"},
	{"Settings", "settings"},
	{"Log in", "login"},
	{"Earlier threads", "resume"},
	{"New thread", "new"},
	{"Compact context", "compact"},
	{"Clear context", "clear"},
	{"Fork at a turn", "fork"},
	{"Branches", "tree"},
	{"Rewind", "revert"},
	{"Advisor", "advisor"},
	{"Mail", "mail"},
	{"Review changes", "review"},
	{"Keyboard shortcuts", "help"},
	{"Endpoints", "remote"},
	{"Runner", "runner"},
	{"MCP servers", "mcp"},
	{"Changes", "changes"},
	{"Files", "files"},
	{"Terminal", "terminal"},
	{"Diagnostics", "doctor"},
	{"Failures", "failures"},
	{"Preset", "preset"},
	{"Usage", "usage"},
	{"Callers", "flow"},
	{"Agents", "agents"},
	{"Side question", "btw"},
	{"Undo files", "undo-files"},
	{"Report a bug", "bug"},
	{"Handoff", "handoff"},
	{"Copy output", "copy"},
	{"Keywords", "keywords"},
	{"Sandbox", "sandbox"},
}

func menuView(key0 state.ThreadKey, activeTurn string) *state.View {
	snap := connectedView(manyRows(1)...)
	tv := openThread(key0, "Thread 0")
	tv.ActiveTurn = activeTurn
	snap.Threads = []*state.ThreadView{tv}
	return snap.View()
}

func TestApplicationMenuOpensEveryPaletteDestinationForTheOpenThread(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 1600)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	for _, d := range paletteDestinations {
		h.click(v, appMenuLabel)
		h.click(v, d.label)
		if d.panel == sandboxRoute {
			if !h.shell.panel.showing(sandboxRoute) {
				t.Fatalf("%q did not open built-in sandbox panel", d.label)
			}
		} else {
			got := h.panels[d.panel].opened
			if len(got) != 1 || got[0].Panel != d.panel || got[0].Thread != key0 {
				t.Fatalf("%q opened %s with %+v, want one route for %v", d.label, d.panel, got, key0)
			}
		}
		h.shell.closePanel()
		h.frame(v)
	}
}

func TestApplicationMenuStatesTheMissingThreadAndOpensNothing(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 1600)
	v := connectedView().View()
	h.settle(v)
	h.click(v, appMenuLabel)
	for _, d := range []struct{ label, panel string }{
		{"Compact context", "compact"},
		{"Clear context", "clear"},
		{"Fork at a turn", "fork"},
		{"Branches", "tree"},
		{"Rewind", "revert"},
		{"Advisor", "advisor"},
		{"Mail", "mail"},
		{"Review changes", "review"},
		{"Runner", "runner"},
		{"Changes", "changes"},
		{"Files", "files"},
		{"Terminal", "terminal"},
		{"Callers", "flow"},
		{"Agents", "agents"},
		{"Side question", "btw"},
		{"Undo files", "undo-files"},
		{"Handoff", "handoff"},
		{"Copy output", "copy"},
	} {
		checkNeedsThread(t, h, d.label)
		h.click(v, d.label)
		if len(h.panels[d.panel].opened) != 0 {
			t.Fatalf("%q opened %s without a thread", d.label, d.panel)
		}
	}
	for _, label := range []string{"Model", "Settings", "Log in", "Earlier threads", "New thread", "Keyboard shortcuts", "Endpoints", "MCP servers", "Diagnostics", "Failures", "Preset", "Usage", "Report a bug", "Keywords", "Sandbox", newWindowEntry, closeWindowEntry} {
		if n, ok := h.button(label); !ok || n.Desc.Disabled {
			t.Fatalf("%q without a thread: found %v, disabled %v, want an enabled entry", label, ok, n.Desc.Disabled)
		}
	}
}

func checkNeedsThread(t *testing.T, h *harness, label string) {
	t.Helper()
	n, ok := h.button(label)
	if !ok || !n.Desc.Disabled || !strings.Contains(n.Desc.Description, needsThreadText) {
		t.Fatalf("%q without a thread: found %v, disabled %v, description %q", label, ok, n.Desc.Disabled, n.Desc.Description)
	}
	if !h.has(label + " · " + needsThreadText) {
		t.Fatalf("%q does not show its reason: %v", label, h.labels())
	}
}

func TestApplicationMenuSendsTheIdleOnlyDestinationsToThePanelGuardWithTheRunningThread(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 1600)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "turn-1")
	h.settle(v)
	h.click(v, "Thread 0")
	for _, d := range []struct{ label, panel string }{
		{"Compact context", "compact"}, {"Clear context", "clear"}, {"Fork at a turn", "fork"}, {"Branches", "tree"}, {"Rewind", "revert"}, {"Undo files", "undo-files"}, {"Handoff", "handoff"},
	} {
		h.click(v, appMenuLabel)
		if n, ok := h.button(d.label); !ok || n.Desc.Disabled {
			t.Fatalf("%q while a turn runs: found %v, disabled %v, want an entry that opens the refusal", d.label, ok, n.Desc.Disabled)
		}
		h.click(v, d.label)
		if got := h.panels[d.panel].opened; len(got) != 1 || got[0] != (Route{Panel: d.panel, Thread: key0}) {
			t.Fatalf("%q opened %+v while a turn runs, want one route naming the running thread %v", d.label, got, key0)
		}
		h.shell.closePanel()
		h.frame(v)
	}
}

func clickStart(h *harness, v *state.View, description string) {
	h.t.Helper()
	for _, n := range h.nodes {
		if n.Desc.Label == startLabel && n.Desc.Description == description {
			h.clickAt(n.Desc.Bounds)
			h.frame(v)
			return
		}
	}
	h.t.Fatalf("no %q button described %q among %v", startLabel, description, h.labels())
}

func TestEveryStartThreadButtonTargetsItsEndpointEvenWhileATurnRuns(t *testing.T) {
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	for _, c := range []struct {
		name, button, turn string
		want               state.ThreadKey
	}{
		{"sidebar while a turn runs", "", "turn-1", state.ThreadKey{Endpoint: local}},
		{"another lane while a turn runs", "on lab", "turn-1", state.ThreadKey{Endpoint: remote}},
		{"sidebar while idle", "", "", state.ThreadKey{Endpoint: local}},
		{"another lane while idle", "on lab", "", state.ThreadKey{Endpoint: remote}},
	} {
		h := newHarness(t)
		h.size = image.Pt(1280, 1200)
		snap := twoLanes(loaded(manyRows(1)...), loaded(), client.PhaseConnected)
		tv := openThread(key0, "Thread 0")
		tv.ActiveTurn = c.turn
		snap.Threads = []*state.ThreadView{tv}
		v := snap.View()
		h.settle(v)
		h.click(v, "Thread 0")
		clickStart(h, v, c.button)
		if got := h.panels["new"].opened; len(got) != 1 || got[0] != (Route{Panel: "new", Thread: c.want}) {
			t.Errorf("%s: Start thread opened %+v, want one new-thread route for %v", c.name, got, c.want)
		}
	}
}

func TestApplicationMenuStaysInsideASmallWindowAndTabReachesEveryEntry(t *testing.T) {
	for _, size := range []image.Point{{X: 1280, Y: 400}, {X: 320, Y: 320}} {
		menuFitsAndTabReachesEveryEntry(t, size)
	}
}

func menuFitsAndTabReachesEveryEntry(t *testing.T, size image.Point) {
	t.Helper()
	h := newHarness(t)
	h.size = size
	v := connectedView().View()
	h.settle(v)
	if size.X <= int(theme.ShellStackWidth) {
		h.click(v, sidebarToggleLabel)
		h.settle(v)
	}
	h.click(v, appMenuLabel)
	h.frame(v)
	want := []string{
		"Model", settingsEntry, "Log in", "Earlier threads", "New thread",
		"Compact context", "Clear context", "Fork at a turn", "Branches", "Rewind", "Advisor",
		"Mail", "Review changes", keysEntry, "Endpoints", "Runner",
		"MCP servers", "Changes", "Files", "Terminal", diagnosticsEntry,
		"Failures", "Preset", "Usage", "Callers", "Agents", "Side question",
		"Undo files", "Report a bug", "Handoff", "Copy output", "Keywords",
		"Run recipe", "Sandbox", newWindowEntry, closeWindowEntry,
	}
	for i, label := range want {
		if i > 0 {
			h.router.MoveFocus(key.FocusForward)
			h.router.RevealFocus(image.Rectangle{Max: h.size})
			h.frame(v)
			h.frame(v)
		}
		if h.shell.focus.focusedLast != &h.shell.apps.items[i] {
			t.Fatalf("after %d Tab presses the focus is not on %q", i, label)
		}
		n, ok := h.button(label)
		inside := image.Rect(16, 0, size.X-16, size.Y-16)
		if !ok || !n.Desc.Bounds.In(inside) || n.Desc.Bounds.Dy() != 36 {
			t.Fatalf("%q is focused at %v, found %v, want a whole 36 px row inside %v of a %v window", label, n.Desc.Bounds, ok, inside, size)
		}
	}
}

func TestApplicationMenuOpensTheKeyListForTheComposerItLeft(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.focus(v, h.composer.FocusTag())
	h.click(v, appMenuLabel)
	h.click(v, keysEntry)
	got := h.panels["help"].opened
	if len(got) != 1 || got[0].Context != contextComposer || got[0].Thread != key0 {
		t.Fatalf("the menu opened help with %+v, want one route for the composer of %v", got, key0)
	}
}

func TestApplicationMenuOpensTheKeyListForTheTranscriptItLeft(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.focus(v, h.composer.FocusTag())
	h.focus(v, h.transcript.FocusTag())
	h.click(v, appMenuLabel)
	h.click(v, keysEntry)
	if got := h.panels["help"].opened; len(got) != 1 || got[0].Context != contextTranscript {
		t.Fatalf("the menu opened help with %+v, want the transcript context", got)
	}
}

func TestApplicationMenuRunsTheWindowActionsOnce(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 1600)
	v := connectedView().View()
	h.settle(v)
	h.click(v, appMenuLabel)
	h.click(v, newWindowEntry)
	h.click(v, appMenuLabel)
	h.click(v, closeWindowEntry)
	if h.windows.opened != 1 || h.windows.closed != 1 {
		t.Fatalf("window actions ran %+v, want one of each", h.windows)
	}
}

func TestEscapeClosesTheApplicationMenuAndKeepsItsButtonFocused(t *testing.T) {
	h := newHarness(t)
	v := connectedView().View()
	h.settle(v)
	h.click(v, appMenuLabel)
	h.frame(v)
	if _, ok := h.button(settingsEntry); !ok {
		t.Fatalf("the menu did not open: %v", h.labels())
	}
	h.press(v, key.NameEscape, 0)
	h.frame(v)
	if _, ok := h.button(settingsEntry); ok {
		t.Fatal("Escape left the application menu open")
	}
	if !h.shell.focus.usable(&h.shell.apps.toggle) || h.shell.focus.focusedLast != &h.shell.apps.toggle {
		t.Fatal("focus did not return to the menu button")
	}
}
