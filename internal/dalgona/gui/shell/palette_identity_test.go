//go:build gui

package shell

import (
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func typePaletteQuery(h *harness, v *state.View, query string) {
	h.settle(v)
	h.press(v, "K", key.ModShortcut)
	h.settle(v)
	h.router.Queue(key.EditEvent{Text: query}, key.SelectionEvent{Start: len(query), End: len(query)})
	h.settle(v)
}

func displayedPaletteRow(h *harness, label, detail string) input.SemanticNode {
	h.t.Helper()
	for _, n := range h.nodes {
		d := n.Desc
		if d.Class == semantic.Button && !d.Disabled && d.Label == label && strings.Contains(d.Description, detail) {
			return n
		}
	}
	h.t.Fatalf("no enabled palette row %q with detail %q among %v", label, detail, h.labels())
	return input.SemanticNode{}
}

func submitDisplayedRow(h *harness, _, after *state.View, row input.SemanticNode) {
	h.t.Helper()
	if !row.Desc.Selected {
		h.t.Fatalf("Return target not selected: %+v", row.Desc)
	}
	h.press(after, key.NameReturn, 0)
	h.settle(after)
}

func clickDisplayedRow(h *harness, before, after *state.View, row input.SemanticNode) {
	b := row.Desc.Bounds
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	h.frame(before)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	h.settle(after)
}

func requirePaletteRetry(t *testing.T, h *harness, from state.ThreadKey, query string) {
	t.Helper()
	if got := h.take(); len(got) != 0 || h.shell.Open() != from {
		t.Fatalf("stale activation from %v opened %v or sent %v", from, h.shell.Open(), got)
	}
	if p := &h.shell.palette; !p.open || p.query() != query {
		t.Fatalf("want palette still open with %q, got open=%v query=%q", query, p.open, p.query())
	}
}

func TestPaletteActivationBindsToDisplayedRow(t *testing.T) {
	const title = "Quartz rollout"
	row := summary("build", title, "")
	here := state.ThreadKey{Endpoint: local, Thread: row.ID}
	lab := state.ThreadKey{Endpoint: remote, Thread: row.ID}
	before := twoLanes(loaded(row), loaded(row), client.PhaseConnected).View()
	swapped := twoLanes(loaded(row), loaded(row), client.PhaseConnected)
	slices.Reverse(swapped.Endpoints)
	remaining := twoLanes(loaded(), loaded(row), client.PhaseConnected).View()

	for _, action := range []struct {
		name, endpoint string
		want           state.ThreadKey
		send           func(*harness, *state.View, *state.View, input.SemanticNode)
	}{
		{"Submit", "local", here, submitDisplayedRow},
		{"PressRelease", "lab", lab, clickDisplayedRow},
	} {
		t.Run(action.name+"/reordered", func(t *testing.T) {
			h := newHarness(t)
			typePaletteQuery(h, before, title)
			action.send(h, before, swapped.View(), displayedPaletteRow(h, title, action.endpoint))
			requireOnlyOpen(t, h, action.want)
		})
		t.Run(action.name+"/removed", func(t *testing.T) {
			h := newHarness(t)
			typePaletteQuery(h, before, title)
			action.send(h, before, remaining, displayedPaletteRow(h, title, "local"))
			requirePaletteRetry(t, h, state.ThreadKey{}, title)
			action.send(h, remaining, remaining, displayedPaletteRow(h, title, "lab"))
			requireOnlyOpen(t, h, lab)
		})
		t.Run(action.name+"/disabled", func(t *testing.T) {
			const query = "Compact context"
			idle, busy := requestLanes(), requestLanes()
			from := addRequestThread(&idle, idle.Endpoints[0].Link, "work", "Work").Key
			addRequestThread(&busy, busy.Endpoints[0].Link, "work", "Work").ActiveTurn = "turn-1"
			busy.Lanes[remote] = loaded(summary(lab.Thread, query+" notes", ""))
			v, running := idle.View(), busy.View()
			h := newHarness(t)
			h.shell.Adopt(from)
			typePaletteQuery(h, v, query)
			action.send(h, v, running, displayedPaletteRow(h, query, "Compact"))
			requirePaletteRetry(t, h, from, query)
			if opened := h.panels["compact"].opened; len(opened) != 0 {
				t.Fatalf("turn started but compact ran: %v", opened)
			}
			action.send(h, running, running, displayedPaletteRow(h, query+" notes", "lab"))
			got := h.take()
			if len(got) != 2 || h.shell.Open() != lab || !containsIntent(got, state.OpenView{Window: testWindow, Thread: lab}) || !containsIntent(got, state.CloseView{Window: testWindow, Thread: from}) {
				t.Fatalf("fresh activation should move from %v to %v, got open %v, intents %v", from, lab, h.shell.Open(), got)
			}
		})
	}
}

func TestPaletteDirectionSelectsTheNearestEndAfterRemoval(t *testing.T) {
	before := connectedView(summary("removed", "Quartz previous", "")).View()
	after := connectedView(summary("north", "Quartz north", ""), summary("south", "Quartz south", "")).View()
	for _, tc := range []struct {
		name   key.Name
		thread string
	}{
		{key.NameDownArrow, "north"},
		{key.NameUpArrow, "south"},
		{key.NamePageDown, "north"},
		{key.NamePageUp, "south"},
	} {
		t.Run(string(tc.name), func(t *testing.T) {
			h := newHarness(t)
			typePaletteQuery(h, before, "Quartz")
			h.settle(after)
			h.press(after, tc.name, 0)
			h.press(after, key.NameReturn, 0)
			h.settle(after)
			requireOnlyOpen(t, h, state.ThreadKey{Endpoint: local, Thread: tc.thread})
		})
	}
}

func TestPaletteRejectsActivationFromAnEarlierDelivery(t *testing.T) {
	first, _ := waitingRouteSnapshot(1, "approval")
	next, source := waitingRouteSnapshot(1, "approval")
	source.Requests[0].Arrival = 14
	source.Requests[1].Arrival = 15
	before, after := first.View(), next.View()
	h := newHarness(t)
	h.ax = accesstest.New()
	h.settle(before)
	searchWaitingCommand(h, before)
	item := h.ax.Find(t, nextWaitingCommand, platform.RoleMenuItem)
	if item.Disabled || item.Bounds.Empty() {
		t.Fatal("waiting command was not available before replacement")
	}
	h.frame(after, item)
	h.settle(after)
	requirePaletteRetry(t, h, state.ThreadKey{}, nextWaitingCommand)
	fresh := h.ax.Find(t, nextWaitingCommand, platform.RoleMenuItem)
	h.ax.Request(t, fresh, platform.ActionActivate)
	h.settle(after)
	requireOnlyOpen(t, h, source.Key)
}
