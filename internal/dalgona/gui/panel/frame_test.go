//go:build gui

package panel

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func compactHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	return h
}

func TestTabAndShiftTabStayInsideThePanel(t *testing.T) {
	h := compactHarness(t)
	run, dismiss := &h.panels.context.op.run.Clickable, &h.panels.frame.dismiss.Clickable
	if !h.focused(run) {
		t.Fatalf("opening did not focus the first panel control")
	}
	for i, want := range []any{dismiss, run, dismiss} {
		h.press(key.NameTab, 0)
		if h.focused(&h.outside) || !h.focused(want) {
			t.Fatalf("Tab %d moved focus outside the panel or out of order", i+1)
		}
	}
	h.press(key.NameTab, key.ModShift)
	if !h.focused(run) {
		t.Fatal("Shift+Tab did not move back to the previous panel control")
	}
}

func TestStepMovesFocusAlongTheRingInBothDirections(t *testing.T) {
	h := compactHarness(t)
	run, dismiss := &h.panels.context.op.run.Clickable, &h.panels.frame.dismiss.Clickable
	for i, move := range []struct {
		step int
		want any
	}{{1, dismiss}, {1, run}, {-1, dismiss}, {-1, run}} {
		h.panels.frame.Step(h.gtx(new(op.Ops)), move.step)
		h.settle()
		if !h.focused(move.want) {
			t.Fatalf("Step %d (%+d) did not reach the neighbouring ring control", i+1, move.step)
		}
	}
}

func TestEscapeClosesThePanelAndStopsWatching(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	call := h.call("thread/compact/start")
	h.running(call)
	h.take()
	h.press(key.NameEscape, 0)
	if h.closed != 1 {
		t.Fatalf("Escape closed the panel %d times, want 1", h.closed)
	}
	cancels := submitted[state.CancelCall](h.take())
	if len(cancels) != 1 || cancels[0].ID != call.ID {
		t.Fatalf("closing released %v, want the compaction call %s", cancels, call.ID)
	}
}

func TestBusyControlShowsProgressAndRejectsDuplicates(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	call := h.call("thread/compact/start")
	h.running(call)
	h.settle()
	if _, ok := h.button("Compacting"); !ok {
		t.Fatalf("busy control shows no progress: %q", h.labels())
	}
	h.click("Compacting")
	if n := len(submitted[state.Call](h.intents)); n != 1 {
		t.Fatalf("busy activation sent %d compaction calls, want 1", n)
	}
	if _, ok := h.button("Close"); !ok {
		t.Fatal("busy panel lost its Close action")
	}
	h.want("Closing stops watching; the daemon finishes the operation.")
}

func TestMinimumWindowLargeTextPanels(t *testing.T) {
	advisor := threadPanel(t, "advisor", "")
	advisor.answer(advisor.call("dalgona/advisor/status"), []rpc.AdvisorState{{Name: "critic", Model: "openai/main"}})
	model := modelPanelWith(t, sampleModels, rpc.ConfigValues{Model: "openai/main"})
	decider := openDecider(t, "")
	for _, tc := range []struct {
		name    string
		h       *harness
		actions []string
	}{
		{"model", model, []string{"Use model", "Close"}},
		{"advisor", advisor, []string{"Turn advisor off", "Reset advisor", "Close"}},
		{"resume", resumeHarness(t), []string{"Close"}},
		{"preset", decider, []string{"Close"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.h
			h.size, h.textScale = image.Pt(320, 320), 2
			h.settle()
			for _, label := range tc.actions {
				n, ok := h.button(label)
				if !ok || n.Desc.Bounds.Empty() || !n.Desc.Bounds.In(image.Rectangle{Max: h.size}) {
					t.Errorf("%q unreachable: %v, labels %q", label, n.Desc.Bounds, h.labels())
				}
			}
		})
	}
	status, _ := decider.button("Decider · Automatic · Smol · Not checked")
	change, found := decider.button("Change decider")
	if !found || status.Desc.Bounds.Dx() < decider.size.X/2 || change.Desc.Bounds.Min.Y < status.Desc.Bounds.Max.Y {
		t.Errorf("decider controls did not stack: %v, %v", status.Desc.Bounds, change.Desc.Bounds)
	}
	checkModelScroll(t, model)
}

func checkModelScroll(t *testing.T, model *harness) {
	t.Helper()
	heading, ok := model.nodeLabel("Models")
	if !ok {
		t.Fatalf("missing model list: %q", model.labels())
	}
	footer, _ := model.button("Use model")
	top, bottom := heading.Desc.Bounds.Min.Y, footer.Desc.Bounds.Min.Y
	if bottom-top < int(theme.ControlHeight) {
		t.Fatalf("model viewport too short: %d to %d", top, bottom)
	}
	for range 30 {
		n, visible := model.node(semantic.RadioButton, "Tiny")
		if visible && n.Desc.Bounds.Min.Y >= top && n.Desc.Bounds.Min.Y < bottom {
			return
		}
		model.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(160, float32((top+bottom)/2)), Scroll: f32.Pt(0, 32)})
		model.frame()
	}
	t.Fatalf("cannot scroll to Tiny: %q", model.labels())
}

func TestTitleAndFooterStayReachableWhenTheBodyOverflows(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "fork", Thread: threadA})
	turns := make([]rpc.TreeTurn, 60)
	for i := range turns {
		turns[i] = rpc.TreeTurn{TurnID: "t" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Preview: "turn preview"}
	}
	h.answer(h.call("dalgona/thread/tree"), rpc.ThreadTreeResponse{Turns: turns})
	bounds := image.Rectangle{Max: h.size}
	title, ok := h.nodeLabel("Fork at a turn")
	footer, _ := h.button("Fork here")
	if !ok || !title.Desc.Bounds.Min.In(bounds) || title.Desc.Bounds.Min.Y >= footer.Desc.Bounds.Min.Y {
		t.Fatalf("title starts outside the window or below the footer: %v", title.Desc.Bounds)
	}
	for _, label := range []string{"Fork here", "Close"} {
		n, ok := h.button(label)
		if !ok || !n.Desc.Bounds.In(bounds) {
			t.Fatalf("footer control %q is unreachable at the minimum window: %v", label, n.Desc.Bounds)
		}
	}
}

func (h *harness) nodeLabel(label string) (input.SemanticNode, bool) {
	for _, node := range h.nodes {
		if node.Desc.Label == label {
			return node, true
		}
	}
	return input.SemanticNode{}, false
}

func TestRunningTurnRefusesGuardedPanelsWithInterruptAndClose(t *testing.T) {
	for _, panel := range []string{"compact", "clear", "fork", "tree", "revert"} {
		h := newHarness(t)
		h.thread = threadA
		h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
		h.open(shell.Route{Panel: panel, Thread: threadA})
		h.want("/"+panel+" is unavailable while a turn is working", "Turn turn-9 is working in Parser work")
		if calls := submitted[state.Call](h.take()); len(calls) != 0 {
			t.Fatalf("%s entered while a turn runs: %v", panel, calls)
		}
		h.click("Interrupt")
		interrupts := submitted[state.Interrupt](h.take())
		if len(interrupts) != 1 || interrupts[0] != (state.Interrupt{Window: window, Thread: threadA, Turn: "turn-9"}) {
			t.Fatalf("%s interrupt %v did not target turn-9 of thread-a", panel, interrupts)
		}
		h.click("Interrupting")
		if again := submitted[state.Interrupt](h.take()); len(again) != 0 {
			t.Fatalf("%s busy Interrupt sent again: %v", panel, again)
		}
		if _, ok := h.button("Close"); !ok {
			t.Fatalf("%s refusal has no Close", panel)
		}
	}
}

func TestNewThreadOpensWhileAnotherTurnRuns(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
	h.open(shell.Route{Panel: "new", Thread: threadA})
	h.want("Start a new thread?")
	if _, ok := h.button("Interrupt"); ok {
		t.Fatal("/new was refused while another turn ran")
	}
}

func TestInterruptedRefusalNeedsANewInvocation(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	h.click("Interrupt")
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.settle()
	h.want("The turn has stopped. Choose /compact again to continue.")
	if _, ok := h.button("Compact"); ok {
		t.Fatal("the refusal turned into the compaction panel without a new invocation")
	}
	if calls := submitted[state.Call](h.take()); len(calls) != 0 {
		t.Fatalf("interruption started %v", calls)
	}
}

func TestPendingActionKeepsTheThreadItWasOpenedFor(t *testing.T) {
	h := compactHarness(t)
	h.thread = threadB
	h.snap.Threads = append(h.snap.Threads, idleThread(threadB, "Other"))
	h.settle()
	h.click("Compact")
	call := h.call("thread/compact/start")
	if call.Endpoint != threadA.Endpoint || params[rpc.ThreadCompactStartParams](t, call).ThreadID != threadA.Thread {
		t.Fatalf("compaction went to %s %v after the window changed threads", call.Endpoint, call.Params)
	}
}

func TestAClosedPanelResultDoesNotReachTheNextPanel(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	first := h.call("thread/compact/start")
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	h.fail(first, "late failure")
	h.reject("late failure")
	if _, ok := h.node(semantic.Button, "Compact"); !ok {
		t.Fatal("the reopened panel is not idle")
	}
}

func TestPinnedWayfindingHeaderKeepsContextAndEscAboveOverflowingBody(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "fork", Thread: threadA})
	turns := make([]rpc.TreeTurn, 60)
	for i := range turns {
		turns[i] = rpc.TreeTurn{TurnID: "t" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Preview: "turn preview"}
	}
	h.answer(h.call("dalgona/thread/tree"), rpc.ThreadTreeResponse{Turns: turns})
	bounds := image.Rectangle{Max: h.size}
	footer, _ := h.button("Fork here")
	for _, want := range []string{"Fork at a turn", "Thread: Parser work on local", "Esc"} {
		n, ok := h.nodeLabel(want)
		if !ok || !n.Desc.Bounds.In(bounds) || n.Desc.Bounds.Max.Y > footer.Desc.Bounds.Min.Y {
			t.Fatalf("header wayfinding %q missing or misplaced: present=%v bounds=%v footer=%v", want, ok, n.Desc.Bounds, footer.Desc.Bounds)
		}
	}
}

func TestFocusedFieldEscapeRoutesThroughUnifiedFrameDismissOnce(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "resume"})
	filter := h.panels.resume.filter.ensure()
	if filter == nil {
		t.Fatal("resume filter editor missing")
	}
	h.focus(filter.Tag())
	if !h.focused(filter.Tag()) {
		t.Fatal("resume filter did not receive focus")
	}
	h.press(key.NameEscape, 0)
	if h.closed != 1 {
		t.Fatalf("focused field Escape closed %d times, want 1", h.closed)
	}
}

func TestFrameCoalescesSimultaneousDismissSignalsIntoOneCallback(t *testing.T) {
	h := newHarness(t)
	var frame Frame
	dismissed := 0
	content := Content{
		Title:     "Sample",
		Context:   "Endpoint: local",
		Dismiss:   "Close",
		OnDismiss: func() { dismissed++ },
	}
	frame.Layout(h.gtx(new(op.Ops)), h.env(), content)
	frame.RequestDismiss()
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame.Layout(h.gtx(new(op.Ops)), h.env(), content)
	if dismissed != 1 {
		t.Fatalf("coalesced dismiss fired %d times, want 1", dismissed)
	}
}

func TestFrameCapsStandardModalsAndKeepsWideModals(t *testing.T) {
	if got := modalMaxWidth(Content{Title: "Choose a model"}); got != theme.StatusCompactWidth {
		t.Fatalf("standard modal width = %v, want %v", got, theme.StatusCompactWidth)
	}
	if got := modalMaxWidth(Content{Title: "Files"}); got != theme.ModalMaxWidth {
		t.Fatalf("wide modal width = %v, want %v", got, theme.ModalMaxWidth)
	}
	if got := modalMaxWidth(Content{Title: "Custom", Wide: true}); got != theme.ModalMaxWidth {
		t.Fatalf("explicit wide modal width = %v, want %v", got, theme.ModalMaxWidth)
	}
}

func TestFrameEnterMotionSettlesToZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 800)
	var frame Frame
	frame.Reset()
	content := Content{Title: "Choose a model", Context: "Endpoint: local"}
	run := func(still bool) bool {
		ops := new(op.Ops)
		env := h.env()
		env.Still = still
		frame.Layout(h.gtx(ops), env, content)
		h.router.Frame(ops)
		_, woke := h.router.WakeupTime()
		return woke
	}
	if !run(false) {
		t.Fatal("freshly opened modal did not request entrance animation frame")
	}
	h.now = h.now.Add(theme.MotionEnter)
	run(false)
	for i := range 4 {
		h.now = h.now.Add(16 * time.Millisecond)
		if run(false) {
			t.Fatalf("settled modal frame %d requested unexpected wakeup", i)
		}
	}
	frame.Reset()
	if run(true) {
		t.Fatal("reduced-motion modal requested animation frame")
	}
}

func TestFrameScrimClickDismissesCleanModalsOnly(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 800)
	var frame Frame
	dismissed := 0
	content := Content{Title: "Keys", OnDismiss: func() { dismissed++ }}
	render := func() {
		ops := new(op.Ops)
		frame.Layout(h.gtx(ops), h.env(), content)
		h.router.Frame(ops)
	}
	clickAt := func(pt f32.Point) {
		h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt})
		render()
		h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt})
		render()
	}
	frame.Reset()
	h.now = h.now.Add(theme.MotionEnter)
	render()
	clickAt(f32.Pt(640, 400))
	if dismissed != 0 {
		t.Fatalf("inside-card click dismissed %d times, want 0", dismissed)
	}
	clickAt(f32.Pt(12, 12))
	if dismissed != 1 {
		t.Fatalf("clean scrim click dismissed %d times, want 1", dismissed)
	}
	content = Content{Title: "Log in", OnDismiss: func() { dismissed++ }}
	render()
	clickAt(f32.Pt(12, 12))
	if dismissed != 1 {
		t.Fatalf("blocked scrim click dismissed %d times, want 1", dismissed)
	}
}

func TestDockedFrameOmitsScrimAndEnterMotionWithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(440, 800)
	h.docked = true
	var frame Frame
	frame.Reset()
	dismissed := 0
	content := Content{
		Title:     "Changes",
		Context:   "Thread: Parser work on local",
		OnDismiss: func() { dismissed++ },
	}
	run := func(modal bool) bool {
		ops := new(op.Ops)
		env := h.env()
		env.Still = false
		env.Modal = modal
		frame.Layout(h.gtx(ops), env, content)
		h.router.Frame(ops)
		_, woke := h.router.WakeupTime()
		return woke
	}
	for i := range 4 {
		h.now = h.now.Add(16 * time.Millisecond)
		if run(false) {
			t.Fatalf("docked frame %d requested unexpected animation wakeup", i)
		}
	}
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	run(true)
	if dismissed != 0 {
		t.Fatalf("docked frame under foreground modal consumed Escape (%d dismisses)", dismissed)
	}
	run(false)
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	run(false)
	if dismissed != 1 {
		t.Fatalf("docked frame without foreground modal dismissed %d times on Escape, want 1", dismissed)
	}
}
