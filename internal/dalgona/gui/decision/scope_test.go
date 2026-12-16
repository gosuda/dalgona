//go:build gui

package decision

import (
	"slices"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDockSentHeadPreemptsPinnedApprovalUntilCorrectionAndResolution(t *testing.T) {
	h := newHarness(t)
	late := request("run", methodCommand, 9, commandParams)
	head := request("ask", methodQuestion, 4, choiceParams)
	h.frame(sceneWith(thread(late)))
	h.frame(sceneWith(thread(late, head)))
	if h.must("Accept", semantic.Button).Desc.Disabled || h.showsExactly("Which mode?") {
		t.Fatalf("an unsent arrival displaced the active approval: %q", h.labels())
	}

	sent := head
	sent.Answered, sent.Actionable = true, false
	blocked := sceneWith(thread(late, sent))
	h.pressMod(key.NameReturn, key.ModShortcut)
	h.frame(blocked)
	requireSentQuestion(t, h)
	h.frame(blocked)
	h.press(key.NameEscape)
	h.frame(blocked)
	requireSentQuestion(t, h)

	head.Warning = &state.AnswerWarning{Field: "answers.q1.answers[0]", Reason: "text_too_large", Message: "Shorten the answer."}
	corrected := sceneWith(thread(late, head))
	h.frame(corrected)
	h.click("windows", semantic.CheckBox)
	h.frame(corrected)
	h.click("Submit", semantic.Button)
	h.frame(corrected)
	got := h.onlyAnswer()
	if got.Request != head.Key || !slices.Equal(answersOf(t, got.Result)["q1"], []string{"windows"}) {
		t.Fatalf("correction did not answer the original question: %+v", got)
	}

	remaining := thread(late)
	remaining.Resolved = []state.ResolvedRequest{{Key: head.Key, Method: head.Method, Resolution: "answered"}}
	next := sceneWith(remaining)
	h.frame(next)
	h.frame(next)
	h.pressMod(key.NameReturn, key.ModShortcut)
	h.frame(next)
	if answers := h.answers(); len(answers) != 2 || answers[1].Request != late.Key || decisionOf(t, answers[1].Result) != "accept" {
		t.Fatalf("resolution did not release the later approval: %v", h.submitted)
	}
}

func requireSentQuestion(t *testing.T, h *harness) {
	t.Helper()
	if len(h.submitted) != 0 || !h.shows("Answer sent") || h.showsExactly("Run this command?") {
		t.Fatalf("sent question did not block the pinned approval: labels %q, submitted %v", h.labels(), h.submitted)
	}
	for _, label := range []string{"Submit", "Skip", "Dismiss"} {
		if !h.must(label, semantic.Button).Desc.Disabled {
			t.Fatalf("%s enabled while the question awaits resolution", label)
		}
	}
}

func branchThread(id, parent string) *state.ThreadView {
	tv := thread()
	tv.Key.Thread = id
	tv.Thread = state.ThreadSummary{ID: id, ParentThreadID: parent}
	return tv
}

func TestDockShowsParentHeldRequestOnOpenChild(t *testing.T) {
	child := thread()
	held := request("held", methodCommand, 3, commandParams)
	parent := branchThread("parent", "")
	parent.Children = []state.Child{{Thread: child.Key}}
	parent.Requests = []state.RequestView{held}
	h := newHarness(t)
	sc := sceneWith(child, parent)
	h.frame(sc)
	h.click("Decline", semantic.Button)
	h.frame(sc)
	if got := h.onlyAnswer(); got.Request != held.Key || decisionOf(t, got.Result) != "decline" {
		t.Fatalf("parent-held approval did not go to the open child: %+v", got)
	}
}

func TestDockNonRootShowsDeepDescendantButNotSibling(t *testing.T) {
	branch := branchThread(openThread.Thread, "root")
	middle := branchThread("middle", branch.Key.Thread)
	leaf := branchThread("leaf", middle.Key.Thread)
	sibling := branchThread("sibling", "root")
	inside := request("inside", methodCommand, 5, `{"threadId":"leaf","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"make check","cwd":"/work"}`)
	outside := request("outside", methodCommand, 2, `{"threadId":"sibling","turnId":"u2","itemId":"c2","startedAtMs":1,"command":"make docs","cwd":"/work"}`)
	inside.Key.Thread, outside.Key.Thread = leaf.Key, sibling.Key
	leaf.Requests, sibling.Requests = []state.RequestView{inside}, []state.RequestView{outside}
	h := newHarness(t)
	sc := sceneWith(branch, sibling, leaf, middle)
	h.frame(sc)
	if !h.showsExactly("make check") || h.showsExactly("make docs") {
		t.Fatalf("open branch did not isolate its descendant: %q", h.labels())
	}
	h.click("Accept", semantic.Button)
	h.frame(sc)
	if got := h.onlyAnswer(); got.Request != inside.Key || decisionOf(t, got.Result) != "accept" {
		t.Fatalf("approval did not go to the descendant: %+v", got)
	}
	gone := branchThread("leaf", middle.Key.Thread)
	gone.Resolved = []state.ResolvedRequest{{Key: inside.Key, Method: inside.Method, Resolution: "accepted"}}
	h.frame(sceneWith(branch, sibling, gone, middle))
	if h.dock.Showing() || h.showsExactly("make docs") {
		t.Fatalf("sibling surfaced after descendant resolved: %q", h.labels())
	}
}

func TestDockRetiredResolutionCannotAnnounceOrDiscardCurrentDraft(t *testing.T) {
	root := branchThread("root", "")
	root.Link.Generation++
	ask := request("ask", methodQuestion, 7, choiceParams)
	child := thread(ask)
	child.Link = root.Link
	root.Children = []state.Child{{Thread: child.Key}}
	current := sceneWith(root, child)
	h := newHarness(t)
	h.frame(current)
	h.click("fast", semantic.RadioButton)
	h.frame(current)
	if !h.must("fast", semantic.RadioButton).Desc.Selected {
		t.Fatal("current question did not retain the draft selection")
	}

	retired := thread()
	retired.Resolved = []state.ResolvedRequest{{Key: ask.Key, Method: ask.Method, Resolution: "timedOut"}}
	h.announced = nil
	h.frame(sceneWith(root, retired))
	if len(h.announced) != 0 {
		t.Errorf("retired generation announced a resolution: %v", h.announced)
	}
	h.frame(current)
	if !h.must("fast", semantic.RadioButton).Desc.Selected {
		t.Fatal("retired generation discarded the current draft")
	}

	resolved := *retired
	resolved.Link = root.Link
	h.announced = nil
	h.frame(sceneWith(root, &resolved))
	if h.dock.Showing() || len(h.announced) != 1 || h.announced[0].Kind != platform.AnnounceCompletion {
		t.Fatalf("current resolution did not close and announce the question: %v", h.announced)
	}
}

func TestDockAnnouncesAReplyFirstSeenAfterPreemption(t *testing.T) {
	h := newHarness(t)
	late := request("late", methodCommand, 7, commandParams)
	h.frame(sceneWith(thread(late)))
	early := request("early", methodQuestion, 2, choiceParams)
	early.Actionable, early.Answered = false, true
	h.frame(sceneWith(thread(early, late)))
	late.Actionable, late.Answered = false, true
	h.frame(sceneWith(thread(early, late)))
	h.announced = nil
	remaining := sceneWith(thread(late))
	h.frame(remaining)
	h.frame(remaining)
	h.requireSentProgress("Decision sent")
	if !h.must("Accept", semantic.Button).Desc.Disabled || len(h.submitted) != 0 {
		t.Fatal("redisplaying the submitted request invited a second reply")
	}
}

func TestDockAnnouncesCorrectionReceivedWhileHidden(t *testing.T) {
	h := newHarness(t)
	ask := request("late", methodQuestion, 7, choiceParams)
	h.frame(sceneWith(thread(ask)))
	head := request("earlier", methodCommand, 2, commandParams)
	head.Answered, head.Actionable = true, false
	posted := ask
	posted.Answered, posted.Actionable = true, false
	h.frame(sceneWith(thread(head, posted)))
	ask.Warning = &state.AnswerWarning{Field: "answers", Reason: "invalid_answer", Message: "Choose again."}
	h.frame(sceneWith(thread(head, ask)))
	h.announced = nil
	reopened := sceneWith(thread(ask))
	h.frame(reopened)
	h.frame(reopened)
	if len(h.announced) != 1 || h.announced[0].Kind != platform.AnnounceDecision || h.must("windows", semantic.CheckBox).Desc.Disabled {
		t.Fatalf("the corrected question was not offered once: %v", h.announced)
	}
}

func TestDockAnnouncesCurrentResolutionAfterAStaleView(t *testing.T) {
	h := newHarness(t)
	root := thread()
	root.Link.Generation++
	child := branchThread("worker", openThread.Thread)
	child.Link = root.Link
	ask := request("ask", methodQuestion, 7, choiceParams)
	ask.Key.Thread = child.Key
	child.Requests = []state.RequestView{ask}
	root.Children = []state.Child{{Thread: child.Key}}
	h.frame(sceneWith(root, child))
	h.announced = nil
	gone := branchThread(child.Key.Thread, openThread.Thread)
	gone.Resolved = []state.ResolvedRequest{{Key: ask.Key, Method: ask.Method, Resolution: "timedOut"}}
	h.frame(sceneWith(root, gone))
	if len(h.announced) != 0 {
		t.Fatalf("stale view announced %v", h.announced)
	}
	gone.Link = root.Link
	current := sceneWith(root, gone)
	h.frame(current)
	h.frame(current)
	want := platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Question timed out on box"}
	if !slices.Equal(h.announced, []platform.Announcement{want}) {
		t.Fatalf("current timeout after stale view announced %v", h.announced)
	}
}

func TestDockDoesNotAttributeAnotherConnectionsResolutionToItsCard(t *testing.T) {
	h := newHarness(t)
	ask := request("ask", methodQuestion, 7, choiceParams)
	h.frame(sceneWith(thread(ask)))
	h.announced = nil
	next := thread()
	next.Link.Generation++
	next.Resolved = []state.ResolvedRequest{{Key: ask.Key, Method: ask.Method, Resolution: "answered"}}
	h.frame(sceneWith(next))
	if len(h.announced) != 0 {
		t.Fatalf("replacement connection resolved the old card: %v", h.announced)
	}
}
