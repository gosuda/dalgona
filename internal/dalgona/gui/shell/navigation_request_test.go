//go:build gui

package shell

import (
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const nextWaitingCommand = "Next waiting thread"

func waitingRouteSnapshot(lane int, head string) (state.Snapshot, *state.ThreadView) {
	s := requestLanes()
	tv := addRequestThread(&s, s.Endpoints[lane].Link, "deploy", "Deploy")
	tv.Requests = []state.RequestView{
		{Key: state.RequestKey{Thread: tv.Key, Request: head}, Method: "item/tool/requestUserInput", Arrival: 1, Actionable: true},
		{Key: state.RequestKey{Thread: tv.Key, Request: "later"}, Method: "item/commandExecution/requestApproval", Arrival: 2, Actionable: true},
	}
	return s, tv
}

func searchWaitingCommand(h *harness, v *state.View) {
	h.press(v, "K", key.ModShortcut)
	h.settle(v)
	h.router.Queue(key.EditEvent{Text: nextWaitingCommand}, key.SelectionEvent{Start: len(nextWaitingCommand), End: len(nextWaitingCommand)})
	h.settle(v)
}

func requireOnlyOpen(t *testing.T, h *harness, want state.ThreadKey) {
	t.Helper()
	got := h.take()
	if h.shell.Open() != want || len(got) != 1 || got[0] != (state.OpenView{Window: testWindow, Thread: want}) {
		t.Fatalf("want only navigation to %v, open %v, intents %v", want, h.shell.Open(), got)
	}
}

func waitingButtonEvents(t *testing.T, h *harness, label string) (pointer.Event, pointer.Event) {
	t.Helper()
	button, ok := h.button(label)
	if !ok || button.Desc.Disabled {
		t.Fatalf("no enabled %q among %v", label, h.labels())
	}
	b := button.Desc.Bounds
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	press := pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at}
	release := press
	release.Kind = pointer.Release
	return press, release
}

func requireWaitingMoved(t *testing.T, h *harness) {
	t.Helper()
	if got := h.take(); len(got) != 0 || h.shell.Open() != (state.ThreadKey{}) {
		t.Fatalf("stale waiting action changed thread: open %v, intents %v", h.shell.Open(), got)
	}
	assertHasLabels(t, h, waitingMovedText)
	count := 0
	for _, a := range h.announced {
		if a.Text == waitingMovedText {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("waiting change announced %d times: %v", count, h.announced)
	}
}

func requireWaitingPaletteOpen(t *testing.T, h *harness) {
	t.Helper()
	if p := &h.shell.palette; !p.open || p.query() != nextWaitingCommand {
		t.Fatalf("stale activation lost palette or query: open %v, query %q", p.open, p.query())
	}
	assertButtons(t, h, true, nextWaitingCommand)
}

func TestWaitingActionsRequireFreshClickAfterHeadChange(t *testing.T) {
	previous, _ := waitingRouteSnapshot(1, "previous")
	twin, _ := waitingRouteSnapshot(0, "current")
	current, _ := waitingRouteSnapshot(1, "current")
	v := current.View()
	for _, label := range []string{openThreadAct, nextWaitingCommand} {
		t.Run(label+"/request", func(t *testing.T) { checkFreshWaitingClick(t, label, previous.View(), v) })
		t.Run(label+"/endpoint", func(t *testing.T) { checkFreshWaitingClick(t, label, twin.View(), v) })
	}
}

func checkFreshWaitingClick(t *testing.T, label string, before, after *state.View) {
	t.Helper()
	h := newHarness(t)
	h.settle(before)
	if label == nextWaitingCommand {
		searchWaitingCommand(h, before)
	}
	press, release := waitingButtonEvents(t, h, label)
	h.router.Queue(press)
	h.frame(before)
	h.router.Queue(release)
	h.settle(after)
	requireWaitingMoved(t, h)
	if label == openThreadAct {
		assertHasLabels(t, h, "Deploy on lab")
	} else {
		requireWaitingPaletteOpen(t, h)
	}
	h.click(after, label)
	h.settle(after)
	requireOnlyOpen(t, h, state.ThreadKey{Endpoint: remote, Thread: "deploy"})
}

func TestWaitingNoticeRejectsPressFirstReadOnReplacementFrame(t *testing.T) {
	previous, _ := waitingRouteSnapshot(0, "same")
	current, tv := waitingRouteSnapshot(1, "same")
	before, after := previous.View(), current.View()
	h := newHarness(t)
	h.settle(before)
	assertHasLabels(t, h, "Deploy on local")
	press, release := waitingButtonEvents(t, h, openThreadAct)
	h.router.Queue(press)
	h.frame(after)
	assertHasLabels(t, h, "Deploy on lab")
	h.router.Queue(release)
	h.settle(after)
	requireWaitingMoved(t, h)
	h.click(after, openThreadAct)
	h.settle(after)
	requireOnlyOpen(t, h, tv.Key)
}

func TestWaitingNoticeRetiresQuietlyWithoutAnActivePress(t *testing.T) {
	previous, tv := waitingRouteSnapshot(0, "same")
	current, _ := waitingRouteSnapshot(1, "same")
	before, after := previous.View(), current.View()
	h := newHarness(t)
	h.settle(before)
	h.settle(after)
	press, _ := waitingButtonEvents(t, h, openThreadAct)
	h.router.Queue(press)
	h.frame(after)
	h.router.Queue(pointer.Event{Kind: pointer.Cancel, Source: pointer.Mouse})
	h.settle(before)
	h.click(before, openThreadAct)
	h.settle(before)
	requireOnlyOpen(t, h, tv.Key)
	if h.has(waitingMovedText) {
		t.Fatalf("idle, canceled or completed input reported a stale notice: %v", h.labels())
	}
}

func TestWaitingActionsRejectDisappearedTarget(t *testing.T) {
	previous, _ := waitingRouteSnapshot(1, "first")
	empty := requestLanes()
	const other = "Next waiting thread notes"
	addRequestThread(&empty, empty.Endpoints[0].Link, "notes", other)
	before, after := previous.View(), empty.View()
	t.Run("notice click", func(t *testing.T) {
		h := newHarness(t)
		h.settle(before)
		h.click(after, openThreadAct)
		h.settle(after)
		requireWaitingMoved(t, h)
		assertButtons(t, h, false, openThreadAct)
	})
	for _, action := range []struct {
		name     string
		activate func(*harness)
	}{
		{"palette click", func(h *harness) { h.click(after, nextWaitingCommand) }},
		{"palette Return", func(h *harness) { h.press(after, key.NameReturn, 0) }},
	} {
		t.Run(action.name, func(t *testing.T) {
			h := newHarness(t)
			h.settle(before)
			searchWaitingCommand(h, before)
			action.activate(h)
			h.settle(after)
			requireWaitingMoved(t, h)
			requireWaitingPaletteOpen(t, h)
			assertButtons(t, h, true, other)
		})
	}
}

func TestWaitingPaletteReturnCannotCrossReceiptOrLinkReplacement(t *testing.T) {
	original, _ := waitingRouteSnapshot(1, "first")
	for _, change := range []string{"delivery", "generation"} {
		t.Run(change, func(t *testing.T) {
			h := newHarness(t)
			before := original.View()
			h.settle(before)
			searchWaitingCommand(h, before)
			s, tv := waitingRouteSnapshot(1, "first")
			if change == "delivery" {
				tv.Requests[0].Arrival = 11
				tv.Requests[1].Arrival = 12
			} else {
				s.Endpoints[1].Link.Generation++
				tv.Link = s.Endpoints[1].Link
			}
			after := s.View()
			h.press(after, key.NameReturn, 0)
			h.settle(after)
			requireWaitingMoved(t, h)
			requireWaitingPaletteOpen(t, h)
			h.press(after, key.NameReturn, 0)
			h.settle(after)
			requireOnlyOpen(t, h, tv.Key)
		})
	}
}

func TestWaitingPaletteBlocksIncompleteAndSentFamilies(t *testing.T) {
	incomplete := requestLanes()
	incomplete.Lanes[remote] = state.LaneView{Loaded: true, More: true}
	sent, tv := waitingRouteSnapshot(1, "sent")
	tv.Requests[0].Answered, tv.Requests[0].Actionable = true, false
	for _, tc := range []struct {
		name   string
		view   *state.View
		reason string
	}{
		{"incomplete", incomplete.View(), "Only loaded threads"},
		{"sent before later request", sent.View(), "confirmation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.settle(tc.view)
			assertButtons(t, h, false, openThreadAct)
			searchWaitingCommand(h, tc.view)
			row, ok := h.button(nextWaitingCommand)
			if !ok || !row.Desc.Disabled || !strings.Contains(row.Desc.Description, tc.reason) {
				t.Fatalf("want disabled waiting command explaining %q, got %+v", tc.reason, row.Desc)
			}
			h.press(tc.view, key.NameReturn, 0)
			h.click(tc.view, nextWaitingCommand)
			h.settle(tc.view)
			if got := h.take(); len(got) != 0 || h.shell.Open() != (state.ThreadKey{}) {
				t.Fatalf("disabled command opened %v or submitted %v", h.shell.Open(), got)
			}
		})
	}
}

func TestWaitingPaletteOpensSummaryWithoutCountingOrAnswering(t *testing.T) {
	s := requestLanes()
	row := summary("deploy", "Deploy", "")
	row.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	s.Lanes[remote] = loaded(row)
	v := s.View()
	h := newHarness(t)
	h.settle(v)
	pill, ok := h.button(waitingFilterLabel)
	if !ok || strings.ContainsAny(pill.Desc.Description, "0123456789") {
		t.Fatalf("a summary alone must have an unnumbered waiting filter: %+v", pill.Desc)
	}
	assertButtons(t, h, false, openThreadAct)
	searchWaitingCommand(h, v)
	assertButtons(t, h, true, nextWaitingCommand)
	h.press(v, key.NameReturn, 0)
	h.settle(v)
	requireOnlyOpen(t, h, state.ThreadKey{Endpoint: remote, Thread: "deploy"})
}

func TestWaitingFilterCountsOnlySupportedRequests(t *testing.T) {
	s, tv := waitingRouteSnapshot(1, "unknown")
	tv.Requests[0].Method, tv.Requests[0].Actionable = "item/tool/unsupported", false
	h := newHarness(t)
	h.settle(s.View())
	assertButtonDescription(t, h, waitingFilterLabel, "1 waiting")
	assertHasLabels(t, h, "1 request", "Deploy on lab")
}
