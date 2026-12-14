//go:build gui

package shell

import (
	"image"
	"testing"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func pendingView() *state.View {
	a := state.ThreadKey{Endpoint: local, Thread: "fix"}
	b := state.ThreadKey{Endpoint: remote, Thread: "plan"}
	fix := openThread(a, "Fix the parser")
	fix.Requests = []state.RequestView{{Key: state.RequestKey{Thread: a, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true}}
	plan := openThread(b, "Plan the release")
	plan.Requests = []state.RequestView{
		{Key: state.RequestKey{Thread: b, Request: "r2"}, Method: "item/tool/requestUserInput", Actionable: true},
		{Key: state.RequestKey{Thread: b, Request: "r3"}, Method: "item/fileChange/requestApproval", Answered: true},
	}
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{endpoint(local, "local", client.PhaseConnected), endpoint(remote, "lab", client.PhaseConnected)},
		Lanes:     map[client.EndpointID]state.LaneView{local: loaded(), remote: loaded()},
		Threads:   []*state.ThreadView{fix, plan},
	}
	return snap.View()
}

func TestCloseExplainsPendingDecisionsByEndpoint(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	if !h.shell.Closing(v, CloseScope{}) {
		t.Fatal("close with pending decisions proceeded without asking")
	}
	h.frame(v)
	for _, want := range []string{"On local: Approval in Fix the parser", "On lab: Question in Plan the release", "do not stay open"} {
		if !h.has(want) {
			t.Errorf("close panel lacks %q: %v", want, h.labels())
		}
	}
}

func TestCloseSkipsDecisionsAnotherWindowKeeps(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	elsewhere := func(k state.ThreadKey) bool { return true }
	if h.shell.Closing(v, CloseScope{Elsewhere: elsewhere}) {
		t.Fatal("asked although another window keeps every pending thread")
	}
}

func TestExitUsesTypedCharactersOnFocusedButton(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	h.focus(v, &h.shell.apps.toggle)
	h.press(v, "7", key.ModShift)
	for _, ch := range "/exit" {
		h.router.Queue(key.EditEvent{Text: string(ch)})
		h.frame(v)
	}
	h.press(v, key.NameReturn, 0)
	if h.windows.closed != 1 {
		t.Fatalf("typed exit closed %d windows", h.windows.closed)
	}
}

func TestOnlyExactFilterTextExits(t *testing.T) {
	h := newHarness(t)
	v := waitingFilterSnapshot().View()
	h.settle(v)
	ed := h.shell.sidebar.ensureFilter()
	h.focus(v, ed.Tag())
	for _, text := range []string{"path/exit", "/exit"} {
		h.router.Queue(key.EditEvent{Range: key.Range{End: len(ed.Draft().Text)}, Text: text})
		h.frame(v)
		h.press(v, key.NameReturn, 0)
		if ed.Draft().Text != text || (h.windows.closed == 1) != (text == "/exit") {
			t.Fatalf("typed %q, got %q and %d closes", text, ed.Draft().Text, h.windows.closed)
		}
	}
}

type approvalTitle struct {
	*requestPart
}

func (a *approvalTitle) Layout(gtx layout.Context, _ Env) layout.Dimensions {
	event.Op(gtx.Ops, a)
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: a}); !ok {
			break
		}
	}
	size := image.Pt(gtx.Constraints.Max.X, 32)
	access.Add(gtx, image.Rectangle{Max: size}, platform.SemanticNode{Role: platform.RoleHeading, Name: "Run this command?"}, access.Actions{Tag: a})
	return layout.Dimensions{Size: size}
}

func TestExitFromRequestFocus(t *testing.T) {
	for _, mods := range []key.Modifiers{0, key.ModShift} {
		h := newHarness(t)
		v := pendingView()
		h.request.showing = true
		title := &approvalTitle{h.request}
		h.shell.parts.Request = title
		h.settle(v)
		h.focus(v, title)
		if !h.focused(title) {
			t.Fatal("approval title did not receive focus")
		}
		h.press(v, "/", mods)
		h.router.Queue(key.EditEvent{Text: "/"})
		h.frame(v)
		for i, name := range []key.Name{"E", "X", "I", "T"} {
			h.router.Queue(key.Event{Name: name, State: key.Press}, key.EditEvent{Text: "exit"[i : i+1]})
			h.frame(v)
		}
		h.press(v, key.NameReturn, 0)
		if h.windows.closed != 1 || h.shell.close.asking() {
			t.Errorf("slash modifiers=%v closed=%d confirmation=%t", mods, h.windows.closed, h.shell.close.asking())
		}
	}
}

func TestExitClosesWithoutAnotherDecision(t *testing.T) {
	for _, mode := range []string{"composer", "modal", "queued", "palette"} {
		t.Run(mode, func(t *testing.T) {
			checkUnconditionalExit(t, mode)
		})
	}
}

func checkUnconditionalExit(t *testing.T, mode string) {
	h := newHarness(t)
	v := pendingView()
	if mode == "queued" {
		v = draftView(true)
	}
	h.shell.closeWindow = func() {
		if !h.shell.Closing(v, CloseScope{Terminals: []string{"terminal"}}) {
			h.windows.closed++
		}
	}
	h.settle(v)
	switch mode {
	case "palette":
		h.press(v, "K", key.ModShortcut)
		setPaletteQuery(t, h, v, "/exit")
		h.press(v, key.NameReturn, 0)
	case "composer", "queued":
		h.composer.envs[len(h.composer.envs)-1].CloseWindow()
	case "modal":
		h.shell.Closing(v, CloseScope{})
		h.settle(v)
		for _, name := range []key.Name{"/", "E", "X", "I", "T", key.NameReturn} {
			h.press(v, name, 0)
		}
	}
	h.settle(v)
	if h.windows.closed != 1 || h.shell.close.asking() {
		t.Fatalf("closed=%d pending confirmation=%t", h.windows.closed, h.shell.close.asking())
	}
}

func TestCloseAnywayConfirmsAndKeepOpenAsksAgain(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	h.shell.Closing(v, CloseScope{})
	h.frame(v)
	h.click(v, keepOpenLabel)
	if h.has("Close with pending decisions?") {
		t.Fatal("Keep open left the panel up")
	}
	if !h.shell.Closing(v, CloseScope{}) {
		t.Fatal("a second close did not ask again")
	}
	h.frame(v)
	n, ok := h.button(closeAnywayLabel)
	if !ok {
		t.Fatal("no Close anyway")
	}
	h.clickAt(n.Desc.Bounds)
	if !h.frame(v) {
		t.Fatal("Close anyway did not confirm")
	}
	if h.shell.Closing(v, CloseScope{}) {
		t.Fatal("a confirmed close asked again")
	}
}

func TestEscapeKeepsTheWindowOpen(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	h.shell.Closing(v, CloseScope{})
	h.settle(v)
	h.press(v, key.NameEscape, 0)
	h.frame(v)
	if h.has("Close with pending decisions?") {
		t.Fatal("Escape left the close panel open")
	}
}

func draftView(queued bool) *state.View {
	a := state.ThreadKey{Endpoint: local, Thread: "fix"}
	b := state.ThreadKey{Endpoint: remote, Thread: "plan"}
	typed := state.DraftKey{Endpoint: local, Window: testWindow, Thread: "fix"}
	waiting := state.DraftKey{Endpoint: remote, Window: testWindow, Thread: "plan"}
	elsewhere := state.DraftKey{Endpoint: local, Window: "window-2", Thread: "plan"}
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{endpoint(local, "local", client.PhaseConnected), endpoint(remote, "lab", client.PhaseConnected)},
		Lanes:     map[client.EndpointID]state.LaneView{local: loaded(), remote: loaded()},
		Threads:   []*state.ThreadView{openThread(a, "Fix the parser"), openThread(b, "Plan the release")},
		Drafts:    map[state.DraftKey]state.Draft{typed: {Text: "half a thought"}, elsewhere: {Text: "another window"}},
		FollowUps: map[state.DraftKey][]state.FollowUp{},
	}
	if queued {
		snap.FollowUps[waiting] = []state.FollowUp{{ID: 1, Text: "next"}, {ID: 2, Text: "after"}}
	}
	return snap.View()
}

func TestClosingOneWindowNamesTheDraftsAndFollowUpsItDiscards(t *testing.T) {
	h := newHarness(t)
	v := draftView(true)
	h.settle(v)
	if !h.shell.Closing(v, CloseScope{}) {
		t.Fatal("closing a window with unsent text proceeded without asking")
	}
	h.frame(v)
	for _, want := range []string{unsentTitle, "On local: unsent draft in Fix the parser", "On lab: 2 queued follow-ups in Plan the release", "Other windows keep their own"} {
		if !h.has(want) {
			t.Errorf("close panel lacks %q: %v", want, h.labels())
		}
	}
	if h.has("Plan the release; ") || h.has(decisionsTitle) {
		t.Errorf("close panel names text it keeps: %v", h.labels())
	}
}

func TestClosingTheLastWindowNamesOnlyTextThatWillNotSurvive(t *testing.T) {
	h := newHarness(t)
	v := draftView(true)
	h.settle(v)
	if !h.shell.Closing(v, CloseScope{Final: true}) {
		t.Fatal("queued follow-ups do not survive an exit, but the close did not ask")
	}
	h.frame(v)
	if h.has("unsent draft") {
		t.Fatalf("a saved draft was named as lost: %v", h.labels())
	}
	if !h.has("On lab: 2 queued follow-ups in Plan the release") || !h.has("do not survive closing dalgona") {
		t.Fatalf("close panel lacks the lost follow-ups: %v", h.labels())
	}
}

func TestClosingTheLastWindowWithSavedDraftsDoesNotAsk(t *testing.T) {
	h := newHarness(t)
	if h.shell.Closing(draftView(false), CloseScope{Final: true}) {
		t.Fatal("an exit asked although every draft is saved for restore")
	}
}
