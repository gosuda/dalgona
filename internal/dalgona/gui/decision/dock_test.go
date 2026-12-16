//go:build gui

package decision

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestChildRequestsJoinTheOpenThreadQueueInArrivalOrder(t *testing.T) {
	child := state.ThreadKey{Endpoint: openThread.Endpoint, Thread: "t1-child"}
	parent := thread(request("late", methodCommand, 9, commandParams))
	parent.Children = []state.Child{{Thread: child}}
	childView := &state.ThreadView{Key: child, Live: true, Link: liveLink, Thread: state.ThreadSummary{ID: child.Thread, Name: "lint fixer"}}
	early := request("early", methodPermission, 4, permissionParams)
	early.Key.Thread = child
	childView.Requests = []state.RequestView{early}
	h := newHarness(t)
	h.frame(sceneWith(parent, childView))
	h.must("Allow workspace access?", semantic.Unknown)
	if !h.showsExactly("From subagent lint fixer") || !h.shows("· 1 of 2 · on box") {
		t.Fatalf("the child request is not first in the merged queue; labels %q", h.labels())
	}
	h.click("Allow once", semantic.Button)
	h.frame(sceneWith(parent, childView))
	if got := h.onlyAnswer(); got.Request != early.Key || got.Link != childView.Link {
		t.Fatalf("answered %v on %v, want child request %v on %v", got.Request, got.Link, early.Key, childView.Link)
	}
}

func TestChildRequestListedUnderTheParentKeepsItsOwnKey(t *testing.T) {
	child := state.ThreadKey{Endpoint: openThread.Endpoint, Thread: "t1-child"}
	listed := request("c", methodCommand, 1, commandParams)
	listed.Key.Thread = child
	h := newHarness(t)
	sc := sceneWith(thread(listed))
	h.frame(sc)
	if !h.showsExactly("From subagent t1-child") {
		t.Fatalf("the subagent is not named; labels %q", h.labels())
	}
	h.click("Decline", semantic.Button)
	h.frame(sc)
	if got := h.onlyAnswer().Request; got != listed.Key {
		t.Fatalf("answered %+v, want %+v", got, listed.Key)
	}
}

func TestRootKeepsSentDescendantAheadOfLaterRequestsUntilItLeaves(t *testing.T) {
	root := thread(request("later", methodPermission, 9, permissionParams))
	branch := thread()
	branch.Key.Thread = "branch"
	branch.Thread = state.ThreadSummary{ID: branch.Key.Thread, ParentThreadID: root.Key.Thread}
	leaf := thread(request("sent", methodCommand, 4, commandParams))
	leaf.Key.Thread = "leaf"
	leaf.Thread = state.ThreadSummary{ID: leaf.Key.Thread, ParentThreadID: branch.Key.Thread}
	sent := &leaf.Requests[0]
	sent.Key.Thread, sent.Answered, sent.Actionable = leaf.Key, true, false
	other := thread(request("unrelated", methodPermission, 1, permissionParams))
	other.Key.Thread = "other"
	other.Requests[0].Key.Thread = other.Key
	h := newHarness(t)
	h.frame(sceneWith(root, other, leaf, branch))
	if !h.must("Accept", semantic.Button).Desc.Disabled || !h.shows("Decision sent") || !h.shows("· 1 of 2 · on box") {
		t.Fatalf("expected only the sent descendant and later root request, got %q", h.labels())
	}
	gone := *leaf
	gone.Requests = nil
	h.frame(sceneWith(root, other, &gone, branch))
	h.must("Allow workspace access?", semantic.Unknown)
	if _, kept := h.dock.cards[sent.Key]; kept || len(h.submitted) != 0 {
		t.Fatal("the departed descendant kept its card or sent an answer")
	}
}

func TestParentHeldFileApprovalUsesTheSourceThreadChanges(t *testing.T) {
	parent := fileThread(nil)
	child := fileThread([]rpc.FileChange{{Path: "hello.txt", Kind: "update", Diff: greetingDiff}})
	child.Key.Thread = "child"
	child.Requests = nil
	parent.Children = []state.Child{{Thread: child.Key}}
	parent.Requests[0].Key.Thread = child.Key
	h := newHarness(t)
	sc := sceneWith(parent, child)
	h.frame(sc)
	if h.must("Accept", semantic.Button).Desc.Disabled || !h.shows("new  greeting") {
		t.Fatalf("missing source thread changes: %q", h.labels())
	}
	h.click("Accept", semantic.Button)
	h.frame(sc)
	if got := h.onlyAnswer(); got.Request != parent.Requests[0].Key || got.Link != parent.Link || got.Arrival != parent.Requests[0].Arrival {
		t.Fatalf("file approval used %v on %v at arrival %d instead of the original delivery", got.Request, got.Link, got.Arrival)
	}
}

func TestDisconnectedThreadShowsNoActionableCard(t *testing.T) {
	tv := thread(request("r1", methodCommand, 1, commandParams))
	tv.Live, tv.Offline = false, true
	h := newHarness(t)
	if dims := h.frame(sceneWith(tv)); dims.Size.Y != 0 || h.dock.Showing() {
		t.Fatalf("a disconnected thread still shows a card of height %d", dims.Size.Y)
	}
}

func TestArrivalTakesTitleFocusAndAnnouncesTheEndpoint(t *testing.T) {
	h := newHarness(t)
	sc := sceneWith(thread(request("r1", methodCommand, 1, commandParams)))
	h.frame(sc)
	h.frame(sc)
	if len(h.announced) != 1 || h.announced[0] != (platform.Announcement{Kind: platform.AnnounceDecision, Text: "Approval required on box"}) {
		t.Fatalf("arrival announced %v", h.announced)
	}
	if !h.dock.held {
		t.Fatal("the arriving card did not take focus")
	}
}

func (h *harness) requireSentProgress(status string) {
	h.t.Helper()
	if len(h.announced) != 1 || h.announced[0].Kind != platform.AnnounceProgress {
		h.t.Fatalf("expected one pending status, got %v", h.announced)
	}
	text := h.announced[0].Text
	if !strings.Contains(text, status) || !strings.Contains(text, "box") || strings.Contains(text, "required") {
		h.t.Fatalf("sent request announced %q", text)
	}
}

func TestDockSentApprovalLeavesTheEditorInControl(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	sent := request("posted", methodCommand, 4, commandParams)
	sent.Answered, sent.Actionable = true, false
	blocked := sceneWith(thread(sent))
	h.textInputFocused = true
	h.frame(blocked)
	h.frame(blocked)
	if focus := h.ax.Tree.Snapshot().Focus(); focus != "" {
		t.Fatalf("sent approval took focus from the editor: %q", focus)
	}
	h.textInputFocused = false
	h.frame(blocked)
	h.frame(blocked)
	if focus := h.ax.Tree.Snapshot().Focus(); focus != "" {
		t.Fatalf("sent approval stole focus on repaint: %q", focus)
	}
	h.requireSentProgress("Decision sent")
}

func TestDockSentApprovalReportsProgressUntilResolution(t *testing.T) {
	h := newHarness(t)
	first := request("first", methodQuestion, 9, freeParams)
	h.frame(sceneWith(thread(first)))
	h.must("Answer for Name", semantic.Editor)
	h.announced = nil

	child := branchThread("worker", openThread.Thread)
	sent := request("sent", methodCommand, 4, commandParams)
	sent.Key.Thread, sent.Answered, sent.Actionable = child.Key, true, false
	child.Requests = []state.RequestView{sent}
	next := request("next", methodPermission, 6, permissionParams)
	root := thread(first, next)
	blocked := sceneWith(root, child)
	h.frame(blocked)
	h.frame(blocked)
	if !h.must("Accept", semantic.Button).Desc.Disabled || !h.shows("Decision sent") {
		t.Fatal("the sent approval did not stay visible and disabled")
	}
	h.requireSentProgress("Decision sent")

	gone := branchThread("worker", openThread.Thread)
	gone.Resolved = []state.ResolvedRequest{{Key: sent.Key, Method: sent.Method, Resolution: "timedOut"}}
	resumed := sceneWith(root, gone)
	h.frame(resumed)
	h.frame(resumed)
	completion := platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Request timed out on box"}
	decision := platform.Announcement{Kind: platform.AnnounceDecision, Text: "Workspace access required on box"}
	if len(h.announced) != 3 || h.announced[1] != completion || h.announced[2] != decision {
		t.Fatalf("resolution and queued permission announced %v", h.announced)
	}
	h.click("Allow once", semantic.Button)
	h.frame(resumed)
	if h.onlyAnswer().Request != next.Key {
		t.Fatal("the permission did not receive the answer after resolution")
	}
}

func TestDockSentQuestionAnnouncesOnceWhenReopened(t *testing.T) {
	h := newHarness(t)
	late := request("late", methodCommand, 9, commandParams)
	h.frame(sceneWith(thread(late)))
	h.must("Accept", semantic.Button)
	h.announced = nil

	ask := request("ask", methodQuestion, 4, choiceParams)
	sent := ask
	sent.Answered, sent.Actionable = true, false
	blocked := sceneWith(thread(late, sent))
	h.frame(blocked)
	h.frame(blocked)
	requireSentQuestion(t, h)
	h.requireSentProgress("Answer sent")

	ask.Warning = &state.AnswerWarning{Field: "answers.q1.answers[0]", Reason: "text_too_large", Message: "Shorten the answer."}
	reopened := sceneWith(thread(late, ask))
	h.frame(reopened)
	h.frame(reopened)
	if len(h.announced) != 2 || h.announced[1] != (platform.Announcement{Kind: platform.AnnounceDecision, Text: "Question required on box"}) {
		t.Fatalf("reopened question announced %v", h.announced)
	}
	h.click("Skip", semantic.Button)
	h.frame(reopened)
	if h.onlyAnswer().Request != ask.Key {
		t.Fatal("the correction did not reach the original question")
	}
}

func TestDockSentAskCorrectionAnnouncesOnlyItsWarning(t *testing.T) {
	h := newHarness(t)
	ask := h.offer(clientBatch(t))
	sent := ask
	sent.Answered, sent.Actionable = true, false
	blocked := sceneWith(thread(sent))
	h.textInputFocused = true
	h.frame(blocked)
	h.textInputFocused = false
	h.frame(blocked)
	h.frame(blocked)
	h.requireSentProgress("Answer sent")
	if h.ax.Tree.Snapshot().Focus() != "" {
		t.Fatal("repainting a sent question took focus from the editor")
	}

	ask.Warning = &state.AnswerWarning{Field: "answers", Reason: "invalid_answer", Message: "Check all answers."}
	reopened := sceneWith(thread(ask))
	h.frame(reopened)
	h.frame(reopened)
	if len(h.announced) != 2 || h.announced[1] != (platform.Announcement{Kind: platform.AnnounceFailure, Text: "Check all answers."}) {
		t.Fatalf("structured correction announced %v", h.announced)
	}
}

func TestResolutionAnnouncesItsOutcomeAndReleasesFocus(t *testing.T) {
	h := newHarness(t)
	rv := request("ask", methodQuestion, 1, freeParams)
	h.frame(sceneWith(thread(rv)))
	h.frame(sceneWith(thread(rv)))
	gone := thread()
	gone.Resolved = []state.ResolvedRequest{{Key: rv.Key, Method: methodQuestion, Item: "a1", Resolution: "timedOut"}}
	h.frame(sceneWith(gone))
	last := h.announced[len(h.announced)-1]
	if last != (platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Question timed out on box"}) {
		t.Fatalf("resolution announced %v", h.announced)
	}
	if !h.dock.FocusReleased() || h.dock.FocusReleased() {
		t.Fatal("focus release must be reported exactly once after the focused card closes")
	}
	if _, kept := h.dock.cards[rv.Key]; kept {
		t.Fatal("a resolved request kept its card state")
	}
}

func resolvedPermission(t *testing.T, resolution string) (*harness, bool) {
	t.Helper()
	h := newHarness(t)
	rv := request("w", methodPermission, 1, permissionParams)
	h.frame(sceneWith(thread(rv)))
	h.frame(sceneWith(thread(rv)))
	h.must("Allow workspace access?", semantic.Unknown)
	gone := thread()
	gone.Resolved = []state.ResolvedRequest{{Key: rv.Key, Method: methodPermission, Resolution: resolution}}
	dims := h.frame(sceneWith(gone))
	_, shown := h.node("Allow workspace access?", semantic.Unknown)
	_, kept := h.dock.cards[rv.Key]
	return h, !shown && !kept && dims.Size.Y == 0 && !h.dock.Showing()
}

func TestPermissionCardClosesWhenTheServerResolvesIt(t *testing.T) {
	for resolution, want := range map[string]string{"timedOut": "Request timed out on box", "cancelled": "Request cancelled in another window on box"} {
		h, closed := resolvedPermission(t, resolution)
		if !closed || len(h.submitted) != 0 {
			t.Fatalf("%s left the permission card open or answered it: %v", resolution, h.submitted)
		}
		if last := h.announced[len(h.announced)-1]; last != (platform.Announcement{Kind: platform.AnnounceCompletion, Text: want}) {
			t.Fatalf("%s announced %v", resolution, h.announced)
		}
		if !h.dock.FocusReleased() || h.dock.FocusReleased() {
			t.Fatalf("%s must release focus exactly once", resolution)
		}
	}
}

func nextLink(rv state.RequestView) *state.ThreadView {
	tv := thread(rv)
	tv.Link.Generation++
	return tv
}

func nextArrival(rv state.RequestView) *state.ThreadView {
	rv.Arrival++
	return thread(rv)
}

func TestPermissionReplacementRejectsQueuedInput(t *testing.T) {
	t.Run("reconnect", func(t *testing.T) { checkPermissionInput(t, nextLink) })
	t.Run("redelivery", func(t *testing.T) { checkPermissionInput(t, nextArrival) })
}

func checkPermissionInput(t *testing.T, replace func(state.RequestView) *state.ThreadView) {
	for _, tc := range []struct {
		name  string
		queue func(*harness)
		want  string
	}{
		{"click", func(h *harness) { h.click("Allow once", semantic.Button) }, "allowOnce"},
		{"accessibility", func(h *harness) {
			n := h.ax.Find(h.t, "Allow once", platform.RoleButton)
			h.ax.Request(h.t, n, platform.ActionActivate)
		}, "allowOnce"},
		{"escape", func(h *harness) { h.press(key.NameEscape) }, "decline"},
		{"shortcut", func(h *harness) { h.pressMod(key.NameReturn, key.ModShortcut) }, "allowOnce"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.ax = accesstest.New()
			rv := request("permission", methodPermission, 7, permissionParams)
			sc := sceneWith(thread(rv))
			h.frame(sc)
			h.frame(sc)
			tc.queue(h)
			next := replace(rv)
			h.frame(sceneWith(next))
			h.frame(sceneWith(next))
			if len(h.submitted) != 0 {
				t.Fatalf("old permission input reached the replacement: %v", h.submitted)
			}
			h.checkReplacement("Allow workspace access?")
			tc.queue(h)
			h.frame(sceneWith(next))
			got := h.onlyAnswer()
			if got.Request != rv.Key || got.Link != next.Link || got.Arrival != next.Requests[0].Arrival || decisionOf(t, got.Result) != tc.want {
				t.Fatalf("fresh permission input sent %+v, want %s on %v at arrival %d", got, tc.want, next.Link, next.Requests[0].Arrival)
			}
		})
	}
}

func (h *harness) checkReplacement(title string) {
	h.t.Helper()
	if len(h.announced) != 2 || h.announced[1] != h.announced[0] || h.announced[1].Kind != platform.AnnounceDecision {
		h.t.Fatalf("want one announcement per delivery, got %v", h.announced)
	}
	heading := h.ax.Find(h.t, title, platform.RoleHeading)
	if h.ax.Tree.Snapshot().Focus() != heading.ID || h.dock.FocusReleased() {
		h.t.Fatal("the new heading did not retain dock focus")
	}
}

func TestRetryCannotCrossRequestLinks(t *testing.T) {
	t.Run("reconnect", func(t *testing.T) { checkRetryInput(t, nextLink) })
	t.Run("redelivery", func(t *testing.T) { checkRetryInput(t, nextArrival) })
}

func checkRetryInput(t *testing.T, replace func(state.RequestView) *state.ThreadView) {
	h := newHarness(t)
	rv := request("retry", methodCommand, 1, "")
	rv.Params, rv.Actionable, rv.Err = nil, false, errors.New("digest mismatch")
	h.frame(sceneWith(thread(rv)))
	h.click("Retry", semantic.Button)
	sc := sceneWith(replace(rv))
	h.frame(sc)
	h.frame(sc)
	if len(h.submitted) != 0 {
		t.Fatalf("obsolete Retry acted on the replacement: %v", h.submitted)
	}
	h.click("Retry", semantic.Button)
	h.frame(sc)
	if len(h.submitted) != 1 || h.submitted[0] != (state.RetryDetails{Request: rv.Key}) {
		t.Fatalf("fresh Retry submitted %v", h.submitted)
	}
}

func TestPermissionReplacementDiscardsDeclineNote(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	rv := request("permission", methodPermission, 1, permissionParams)
	h.last = sceneWith(thread(rv))
	h.frame(h.last)
	h.action("Decline with note…")
	h.frame(h.last)
	h.ime.insert("old note")
	h.frame(h.last)
	if h.ax.Find(t, "Decline note", platform.RoleTextField).Value != "old note" {
		t.Fatal("the original decline note did not reach its editor")
	}
	h.press(key.NameReturn)
	next := nextLink(rv)
	h.last = sceneWith(next)
	h.frame(h.last)
	h.frame(h.last)
	if len(h.submitted) != 0 || h.showsExactly("Decline with note") {
		t.Fatalf("old decline editor remained active: %v", h.submitted)
	}
	h.action("Decline")
	got := h.onlyAnswer()
	if len(h.submitted) != 1 || got.Link != next.Link || got.Request != rv.Key || decisionOf(t, got.Result) != "decline" {
		t.Fatalf("expected a fresh decline without steering: %v", h.submitted)
	}
}

func TestBasicOptionActivationStaysWithItsCard(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	sc, rv := questionScene(choiceParams)
	h.frame(sc)
	h.checkOptionReplacement(rv, "windows", platform.RoleCheckBox)
}

func TestStructuredOptionActivationStaysWithItsCard(t *testing.T) {
	h := newHarness(t)
	rv := h.offer(clientBatch(t))
	h.frame(h.last)
	h.checkOptionReplacement(rv, "Memory", platform.RoleRadioButton)
}

func (h *harness) checkOptionReplacement(rv state.RequestView, name string, role platform.Role) {
	h.t.Helper()
	old := h.ax.Find(h.t, name, role)
	if old.Disabled || old.Checked {
		h.t.Fatalf("expected an enabled, unselected %q option on the original card", name)
	}

	replacement := nextLink(rv)
	next := sceneWith(replacement)
	h.frame(next, old)
	h.frame(next)
	current := h.ax.Find(h.t, name, role)
	if current.Checked || len(h.submitted) != 0 {
		h.t.Fatalf("old activation reached the replacement: %q checked=%t, submitted=%v", name, current.Checked, h.submitted)
	}

	replacement.Requests[0].Params = rv.Params.Clone()
	refreshed := sceneWith(replacement)
	h.frame(refreshed, current)
	h.frame(refreshed)
	if !h.ax.Find(h.t, name, role).Checked || len(h.submitted) != 0 {
		h.t.Fatalf("fresh activation must select %q across a same-link refresh without submitting: %v", name, h.submitted)
	}
}

func TestQuestionReplacementRejectsOldEditorSubmission(t *testing.T) {
	t.Run("reconnect", func(t *testing.T) { checkQuestionSubmission(t, nextLink) })
	t.Run("redelivery", func(t *testing.T) { checkQuestionSubmission(t, nextArrival) })
}

func checkQuestionSubmission(t *testing.T, replace func(state.RequestView) *state.ThreadView) {
	h := newHarness(t)
	h.ax = accesstest.New()
	sc, rv := questionScene(freeParams)
	h.last = sc
	h.frame(h.last)
	h.typeInto("Answer for Name", "old")
	h.frame(h.last)
	h.press(key.NameReturn)
	next := replace(rv)
	h.last = sceneWith(next)
	h.frame(h.last)
	h.frame(h.last)
	if len(h.submitted) != 0 {
		t.Fatal("a queued editor submission answered the replacement")
	}
	if h.ax.Find(t, "Answer for Name", platform.RoleTextField).Value != "" {
		t.Fatal("the new question displayed the old draft")
	}
	h.typeInto("Answer for Name", "new")
	h.frame(h.last)
	h.action("Submit")
	got := h.onlyAnswer()
	values := answersOf(t, got.Result)["q1"]
	if got.Link != next.Link || got.Request != rv.Key || got.Arrival != next.Requests[0].Arrival || len(values) != 1 || values[0] != "new" {
		t.Fatal("the new question did not send just its own draft for its own delivery")
	}
}

func TestAskReplacementResetsDraftAndReclaimsEditorFocus(t *testing.T) {
	t.Run("reconnect", func(t *testing.T) { checkAskReplacement(t, nextLink) })
	t.Run("redelivery", func(t *testing.T) { checkAskReplacement(t, nextArrival) })
}

func checkAskReplacement(t *testing.T, replace func(state.RequestView) *state.ThreadView) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	rv := h.offer(offer)
	h.frame(h.last)
	h.step("Note for Storage", semantic.Editor)
	h.ime.insert("private")
	h.textInputFocused = true
	h.frame(h.last)
	rv.Params = rv.Params.Clone()
	h.frame(sceneWith(thread(rv)))
	note := h.ax.Find(t, "Note for Storage", platform.RoleTextField)
	if note.Value != "private" || h.ax.Tree.Snapshot().Focus() != note.ID || len(h.announced) != 1 {
		t.Fatal("same-link refresh lost the edited note or stole focus")
	}
	h.click("Dismiss", semantic.Button)
	next := replace(rv)
	h.last = sceneWith(next)
	h.frame(h.last)
	h.textInputFocused = false
	h.frame(h.last)
	if len(h.submitted) != 0 || h.ax.Find(t, "Note for Storage", platform.RoleTextField).Value != "" {
		t.Fatal("a stale dismissal or private note reached the new Ask")
	}
	h.checkReplacement("Storage")
	h.action("Review")
	h.action("Submit")
	h.assertReply(1, rv.Key, `{"answers":{"q1":{"picks":["o2"]}}}`)
	if got := h.onlyAnswer(); got.Link != next.Link || got.Arrival != next.Requests[0].Arrival {
		t.Fatalf("Ask reply used %v at arrival %d, want %v at arrival %d", got.Link, got.Arrival, next.Link, next.Requests[0].Arrival)
	}
}

func numberedDiff(lines int) string {
	var diff strings.Builder
	diff.WriteString("--- a/big.txt\n+++ b/big.txt\n")
	fmt.Fprintf(&diff, "@@ -1,%d +1,%d @@\n", lines, lines)
	for i := range lines {
		fmt.Fprintf(&diff, " line %03d\n", i+1)
	}
	return diff.String()
}

func (h *harness) top(label string) (int, bool) {
	n, ok := h.node(label, semantic.Unknown)
	return n.Desc.Bounds.Min.Y, ok
}

func (h *harness) anchor(region image.Rectangle, last bool) (string, int) {
	h.t.Helper()
	name, at := "", 0
	for i := 1; i <= 200; i++ {
		label := fmt.Sprintf("line %03d", i)
		y, ok := h.top(label)
		if !ok || y < region.Min.Y || y+int(theme.DiffLineHeight) > region.Max.Y {
			continue
		}
		name, at = label, y
		if !last {
			break
		}
	}
	if name == "" {
		h.t.Fatalf("no diff row is fully inside the details region %v", region)
	}
	return name, at
}

func TestDetailsScrollByTheRegisteredSteps(t *testing.T) {
	h := newHarness(t)
	h.still = true
	h.size = image.Pt(720, 600)
	sc := sceneWith(fileThread([]rpc.FileChange{{Path: "big.txt", Kind: "update", Diff: numberedDiff(200)}}))
	h.frame(sc)
	h.frame(sc)
	region := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	step := int(theme.RequestScrollStep)
	page := max(step, region.Dy()-step)
	if region.Dy() <= 2*step {
		t.Fatalf("the details region is %d tall, too small for this test", region.Dy())
	}
	h.scrollsBy(sc, region, []scrollCheck{{key.NameDownArrow, step}, {key.NamePageDown, page}, {key.NameUpArrow, -step}, {key.NamePageUp, -page}})
	h.press(key.NameEnd)
	h.frame(sc)
	if y, ok := h.top("line 200"); !ok || y+int(theme.DiffLineHeight) > region.Max.Y {
		t.Fatalf("End did not reach the end of the details: %+v", h.dock.details.Position)
	}
	h.press(key.NameHome)
	h.frame(sc)
	if y, ok := h.top("update greeting"); !ok || y < region.Min.Y || y > region.Min.Y+int(theme.Space4) {
		t.Fatalf("Home did not return to the first detail: %+v", h.dock.details.Position)
	}
}

type scrollCheck struct {
	key  key.Name
	want int
}

func (h *harness) scrollsBy(sc scene, region image.Rectangle, checks []scrollCheck) {
	h.t.Helper()
	for _, c := range checks {
		name, before := h.anchor(region, c.want > 0)
		h.press(c.key)
		h.frame(sc)
		if after, ok := h.top(name); !ok || before-after != c.want {
			h.t.Fatalf("%s moved %s by %d, want %d", c.key, name, before-after, c.want)
		}
	}
}

func TestShortDockKeepsHeaderAndActionsInsideItsHeight(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(360, 520)
	sc := sceneWith(fileThread([]rpc.FileChange{{Path: "big.txt", Kind: "update", Diff: numberedDiff(120)}}))
	dims := h.frame(sc)
	if dims.Size.Y > h.size.Y {
		t.Fatalf("the card is %d tall in a %d dock", dims.Size.Y, h.size.Y)
	}
	for _, control := range []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"} {
		if b := h.must(control, semantic.Button).Desc.Bounds; b.Max.Y > h.size.Y || b.Min.Y < 0 {
			t.Fatalf("%s lies outside the dock at %v", control, b)
		}
	}
	if b := h.must("Apply these changes?", semantic.Unknown).Desc.Bounds; b.Min.Y < 0 {
		t.Fatalf("the title scrolled away: %v", b)
	}
}

func TestUnsupportedRequestIsNamedWithoutBlockingTheQueue(t *testing.T) {
	h := newHarness(t)
	odd := request("x", "item/permissions/requestApproval", 1, `{}`)
	h.frame(sceneWith(thread(odd, request("r1", methodCommand, 2, commandParams))))
	h.must("Run this command?", semantic.Unknown)
	if !h.shows("cannot answer item/permissions/requestApproval on box") {
		t.Fatalf("the unsupported request is not named; labels %q", h.labels())
	}
}

func draftScene(i uint64) scene {
	key := state.ThreadKey{Endpoint: openThread.Endpoint, Thread: fmt.Sprintf("t%02d", i)}
	rv := request(fmt.Sprintf("ask%02d", i), methodQuestion, i+1, choiceParams)
	rv.Key.Thread = key
	tv := &state.ThreadView{Key: key, Live: true, Link: liveLink, Requests: []state.RequestView{rv}}
	return sceneWith(tv)
}

func TestUnsentAnswersPastTheLimitStayAndTheBlockedCardNamesTheOldest(t *testing.T) {
	h := newHarness(t)
	for i := range uint64(draftLimit) {
		sc := draftScene(i)
		h.frame(sc)
		h.click("fast", semantic.RadioButton)
		h.frame(sc)
	}
	blocked := draftScene(draftLimit)
	h.frame(blocked)
	if !h.must("fast", semantic.RadioButton).Desc.Disabled || !h.shows("The oldest is request ask00 in thread t00 on box") {
		t.Fatalf("the card past the limit does not stop drafting with a named notice; labels %q", h.labels())
	}
	h.frame(draftScene(0))
	if !h.must("fast", semantic.RadioButton).Desc.Selected {
		t.Fatal("the oldest unsent answer was dropped")
	}
}

func TestDockTextInputFocusedTracksDeclineAndQuestionEditors(t *testing.T) {
	h := newHarness(t)
	cmdScene := sceneWith(thread(request("r1", methodCommand, 1, commandParams)))
	h.frame(cmdScene)
	h.frame(cmdScene)
	gtx := layout.Context{Source: h.router.Source()}
	if h.dock.TextInputFocused(gtx) {
		t.Fatal("TextInputFocused reported true before Decline note opened")
	}
	h.click("Decline with note…", semantic.Button)
	h.frame(cmdScene)
	h.frame(cmdScene)
	if !h.dock.TextInputFocused(gtx) {
		t.Fatal("TextInputFocused reported false while Decline note editor held focus")
	}
	h.press(key.NameEscape)
	h.frame(cmdScene)
	h.frame(cmdScene)
	if h.dock.TextInputFocused(gtx) {
		t.Fatal("TextInputFocused remained true after closing Decline note")
	}

	qScene := sceneWith(thread(request("q1", methodQuestion, 2, freeParams)))
	h.frame(qScene)
	h.click("Answer for Name", semantic.Editor)
	h.frame(qScene)
	h.frame(qScene)
	if !h.dock.TextInputFocused(gtx) {
		t.Fatal("TextInputFocused reported false while Question answer editor held focus")
	}
	h.frame(sceneWith(thread()))
	if h.dock.TextInputFocused(gtx) {
		t.Fatal("TextInputFocused reported true after dock hid")
	}
}

func TestShownIDPinsActiveRequestOnNewArrivalAndAdvancesOnResolve(t *testing.T) {
	h := newHarness(t)
	late := request("late", methodCommand, 9, commandParams)
	h.frame(sceneWith(thread(late)))
	if h.dock.shownID != late.Key {
		t.Fatalf("shownID = %+v, want %+v", h.dock.shownID, late.Key)
	}
	h.must("Run this command?", semantic.Unknown)

	early := request("early", methodPermission, 4, permissionParams)
	h.frame(sceneWith(thread(early, late)))
	if h.dock.shownID != late.Key {
		t.Fatalf("shownID swapped to %+v on arrival, want pinned %+v", h.dock.shownID, late.Key)
	}
	h.must("Run this command?", semantic.Unknown)

	afterLate := thread(early)
	afterLate.Resolved = []state.ResolvedRequest{{Key: late.Key, Method: methodCommand, Resolution: "accepted"}}
	h.frame(sceneWith(afterLate))
	if h.dock.shownID != early.Key {
		t.Fatalf("shownID = %+v after active resolved, want %+v", h.dock.shownID, early.Key)
	}
	h.must("Allow workspace access?", semantic.Unknown)

	afterAll := thread()
	afterAll.Resolved = []state.ResolvedRequest{{Key: early.Key, Method: methodPermission, Resolution: "accepted"}}
	h.frame(sceneWith(afterAll))
	if h.dock.shownID != (state.RequestKey{}) || h.dock.Showing() {
		t.Fatalf("shownID = %+v showing=%v after all resolved, want empty and hidden", h.dock.shownID, h.dock.Showing())
	}
}
