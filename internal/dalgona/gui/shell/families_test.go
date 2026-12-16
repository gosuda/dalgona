//go:build gui

package shell

import (
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func requestLanes() state.Snapshot {
	s := twoLanes(loaded(), loaded(), client.PhaseConnected)
	for i := range s.Endpoints {
		ep := &s.Endpoints[i]
		ep.Link = client.Link{Endpoint: ep.ID, Generation: 7}
	}
	return s
}

func addRequestThread(s *state.Snapshot, link client.Link, id, title string) *state.ThreadView {
	tv := openThread(state.ThreadKey{Endpoint: link.Endpoint, Thread: id}, title)
	tv.Link, tv.Phase = link, client.PhaseConnected
	s.Threads = append(s.Threads, tv)
	lane := s.Lanes[link.Endpoint]
	lane.Rows = append(lane.Rows, summary(id, title, ""))
	s.Lanes[link.Endpoint] = lane
	return tv
}

func mirroredRequests() state.Snapshot {
	s := requestLanes()
	for i, task := range []struct {
		name    string
		arrival uint64
	}{{"Desktop", 30}, {"Release", 10}} {
		link := s.Endpoints[i].Link
		root := addRequestThread(&s, link, "build", task.name+" build")
		worker := addRequestThread(&s, link, "worker", task.name+" checks")
		root.Children = []state.Child{{Thread: worker.Key}}
		worker.Thread.ParentThreadID = root.Key.Thread
		r := state.RequestView{Key: state.RequestKey{Thread: worker.Key, Request: "shared"}, Method: "item/commandExecution/requestApproval", Arrival: task.arrival, Actionable: true}
		root.Requests, worker.Requests = []state.RequestView{r}, []state.RequestView{r}
	}
	publish := addRequestThread(&s, s.Endpoints[0].Link, "publish", "Publish notes")
	publish.Requests = []state.RequestView{{Key: state.RequestKey{Thread: publish.Key, Request: "notes"}, Method: "item/tool/requestUserInput", Arrival: 20, Actionable: true}}
	return s
}

func pressNextFamily(t *testing.T, h *harness, v *state.View, want state.ThreadKey, title string) {
	t.Helper()
	from := h.shell.Open()
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	got := h.take()
	count := 1
	if from.Thread != "" {
		count++
		if !containsIntent(got, state.CloseView{Window: testWindow, Thread: from}) {
			t.Fatalf("moving from %v to %v did not close the previous view: %v", from, want, got)
		}
	}
	if len(got) != count || !containsIntent(got, state.OpenView{Window: testWindow, Thread: want}) {
		t.Fatalf("one shortcut from %v must only navigate to %v, got %v", from, want, got)
	}
	row, ok := h.button(title)
	if h.shell.Open() != want || !ok || !row.Desc.Selected {
		t.Fatalf("open %v, want %v with %q selected among %v", h.shell.Open(), want, title, h.labels())
	}
}

func TestNextRequestShortcutCyclesOncePerFamilyByArrivalAcrossLaneReorder(t *testing.T) {
	h := newHarness(t)
	h.size.Y = 1100
	v := mirroredRequests().View()
	h.settle(v)
	labBuild := state.ThreadKey{Endpoint: remote, Thread: "build"}
	desktopBuild := state.ThreadKey{Endpoint: local, Thread: "build"}
	notes := state.ThreadKey{Endpoint: local, Thread: "publish"}
	before := h.labels()
	pressNextFamily(t, h, v, labBuild, "Release build")
	if !slices.ContainsFunc(before, func(label string) bool {
		return strings.Contains(label, "3 requests") && strings.Contains(label, "lab")
	}) {
		t.Fatalf("the notice must count each source once and name the first endpoint: %v", before)
	}
	assertButtonDescription(t, h, waitingFilterLabel, "3")
	if !h.has("2 requests") {
		t.Fatalf("the open family's child was not excluded from the other requests: %v", h.labels())
	}

	reordered := mirroredRequests()
	slices.Reverse(reordered.Endpoints)
	slices.Reverse(reordered.Threads)
	v = reordered.View()
	h.settle(v)
	pressNextFamily(t, h, v, notes, "Publish notes")
	pressNextFamily(t, h, v, desktopBuild, "Desktop build")
	pressNextFamily(t, h, v, labBuild, "Release build")

	source := state.ThreadKey{Endpoint: remote, Thread: "worker"}
	if !h.shell.Closing(v, CloseScope{Elsewhere: func(k state.ThreadKey) bool { return k != source }}) {
		t.Fatal("opening the root lost the original child request")
	}
	h.frame(v)
	if !h.has("On lab: Approval in Release checks") {
		t.Fatalf("the close guard did not identify the request's source: %v", h.labels())
	}
}

func TestNextRequestShortcutSkipsRetiredGenerationWithoutLosingItsLiveTwin(t *testing.T) {
	h := newHarness(t)
	v := mirroredRequests().View()
	h.settle(v)
	h.click(v, "Desktop build")
	h.take()
	s := mirroredRequests()
	s.Endpoints[1].Link.Generation++
	v = s.View()
	h.settle(v)
	pressNextFamily(t, h, v, state.ThreadKey{Endpoint: local, Thread: "publish"}, "Publish notes")
	pressNextFamily(t, h, v, state.ThreadKey{Endpoint: local, Thread: "build"}, "Desktop build")
	assertButtonDescription(t, h, waitingFilterLabel, "2")
	if !h.has("1 request") {
		t.Fatalf("retired connection still contributes to the request count: %v", h.labels())
	}
}

func siblingRequests(warning *state.AnswerWarning) *state.View {
	s := requestLanes()
	here := addRequestThread(&s, s.Endpoints[0].Link, "worker", "Desktop checks")
	here.Requests = []state.RequestView{{Key: state.RequestKey{Thread: here.Key, Request: "shared"}, Method: "item/tool/requestUserInput", Arrival: 20, Actionable: true}}
	s.Lanes[remote] = loaded(summary("build", "Release build", ""))
	later := addRequestThread(&s, s.Endpoints[1].Link, "publish", "Publish build")
	later.Thread.ParentThreadID = "build"
	later.Requests = []state.RequestView{{Key: state.RequestKey{Thread: later.Key, Request: "deploy"}, Method: "item/commandExecution/requestApproval", Arrival: 30, Actionable: true}}
	first := addRequestThread(&s, s.Endpoints[1].Link, "worker", "Release checks")
	first.Thread.ParentThreadID = "build"
	first.Requests = []state.RequestView{{
		Key: state.RequestKey{Thread: first.Key, Request: "shared"}, Method: "item/tool/requestUserInput", Arrival: 10,
		Answered: warning == nil, Actionable: warning != nil, Warning: warning,
	}}
	return s.View()
}

func TestNextRequestShortcutCannotPassASentHeadAndReopensItsCorrection(t *testing.T) {
	h := newHarness(t)
	worker := state.ThreadKey{Endpoint: remote, Thread: "worker"}
	scope := CloseScope{Elsewhere: func(k state.ThreadKey) bool { return k != worker }}
	v := siblingRequests(nil)
	h.settle(v)
	pressNextFamily(t, h, v, state.ThreadKey{Endpoint: local, Thread: "worker"}, "Desktop checks")
	assertButtonDescription(t, h, waitingFilterLabel, "3")
	if h.shell.Closing(v, scope) {
		t.Fatal("a sent question was offered as a decision before a correction")
	}
	v = siblingRequests(&state.AnswerWarning{Field: "answers.q1.answers[0]", Message: "Choose a listed value"})
	h.settle(v)
	if !h.has("2 requests") {
		t.Fatalf("the correction must reopen the same question without adding a request: %v", h.labels())
	}
	pressNextFamily(t, h, v, worker, "Release checks")
	assertButtonDescription(t, h, "Release checks", "needs an answer")
	if !h.shell.Closing(v, scope) {
		t.Fatal("the corrected question did not reopen on its original source")
	}
	h.settle(v)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open() != worker {
		t.Fatalf("the shortcut escaped the close decision: open %v, intents %v", h.shell.Open(), got)
	}
}

func TestNextRequestShortcutPreservesQueuedFollowUpsUntilConfirmed(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := state.ThreadKey{Endpoint: local, Thread: "build"}
	s.FollowUps = map[state.DraftKey][]state.FollowUp{{Endpoint: local, Thread: from.Thread, Window: testWindow}: {{ID: 1, Text: "Check again"}}}
	v := s.View()
	h.settle(v)
	h.click(v, "Desktop build")
	h.take()
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	assertButtons(t, h, true, cancelLabel, discardLabel)
	if got := h.take(); len(got) != 0 || h.shell.Open() != from || !h.has("Opening Release build") {
		t.Fatalf("the queued switch must ask before opening the next family: %v, %v", got, h.labels())
	}
	h.click(v, cancelLabel)
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open() != from {
		t.Fatalf("cancel switched or discarded the queue: open %v, intents %v", h.shell.Open(), got)
	}
}

func TestNextRequestShortcutDoesNotAnnounceGlobalZeroForAnUnfinishedLane(t *testing.T) {
	h := newHarness(t)
	s := requestLanes()
	s.Lanes[remote] = state.LaneView{Loaded: true, More: true}
	v := s.View()
	h.settle(v)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open() != (state.ThreadKey{}) {
		t.Fatalf("an incomplete list with no known target caused navigation or a reply: %v", got)
	}
	if len(h.announced) != 1 || h.announced[0].Text == "" || !h.has(h.announced[0].Text) {
		t.Fatalf("missing visible, announced coverage notice: %v, %v", h.announced, h.labels())
	}
	if h.has("No threads are waiting for input.") || h.has("0 requests") || h.has("0 waiting") {
		t.Fatalf("unfinished listing was reported as empty: %v", h.labels())
	}
}

func nestedWaitingThreads() state.Snapshot {
	s := requestLanes()
	link := s.Endpoints[1].Link
	addRequestThread(&s, link, "root", "Release")
	branch := addRequestThread(&s, link, "review", "Review")
	branch.Thread.ParentThreadID = "root"
	sibling := addRequestThread(&s, link, "build", "Build")
	sibling.Thread.ParentThreadID = "root"
	leaf := addRequestThread(&s, link, "lint", "Lint")
	leaf.Thread.ParentThreadID = "review"
	leaf.Requests = []state.RequestView{{Key: state.RequestKey{Thread: leaf.Key, Request: "lint"}, Method: "item/commandExecution/requestApproval", Arrival: 4, Actionable: true}}
	return s
}

func TestWaitingNoticeRemainsReachableFromASiblingWindow(t *testing.T) {
	h := newHarness(t)
	h.size.Y = 1080
	v := nestedWaitingThreads().View()
	h.settle(v)
	h.click(v, "Review")
	h.settle(v)
	assertButtons(t, h, false, openThreadAct)
	h.click(v, "Build")
	h.settle(v)
	h.take()
	assertButtons(t, h, true, openThreadAct)
	h.click(v, openThreadAct)
	h.settle(v)
	root := state.ThreadKey{Endpoint: remote, Thread: "root"}
	if got := h.take(); !containsIntent(got, state.OpenView{Window: testWindow, Thread: root}) || h.shell.Open() != root {
		t.Fatalf("sibling notice did not return to the waiting branch: open %v, intents %v", h.shell.Open(), got)
	}
	assertButtons(t, h, false, openThreadAct)
}
