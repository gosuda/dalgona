//go:build gui

package decision

import (
	"bytes"
	"encoding/json/jsontext"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func clientBatch(t *testing.T) rpc.ToolRequestUserInputParams {
	t.Helper()
	data, err := os.ReadFile("../../../dal/tool/ask/testdata/transitions/client-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	offer, err := rpc.DecodeInputOffer(data)
	if err != nil {
		t.Fatal(err)
	}
	return offer
}

func (h *harness) offer(offer rpc.ToolRequestUserInputParams) state.RequestView {
	h.t.Helper()
	params, err := rpc.Marshal(offer)
	if err != nil {
		h.t.Fatal(err)
	}
	r := request("ask", methodQuestion, 1, string(params))
	r.ReceivedAt = h.now
	h.last = sceneWith(thread(r))
	h.ax = accesstest.New()
	return r
}

func (h *harness) step(label string, class semantic.ClassOp) {
	h.t.Helper()
	h.click(label, class)
	h.frame(h.last)
}

func (h *harness) action(label string) {
	h.t.Helper()
	h.step(label, semantic.Button)
}

func (h *harness) replace(name, text string) {
	h.t.Helper()
	n := h.ax.Find(h.t, name, platform.RoleTextField)
	if err := h.ax.Tree.Request(platform.AccessibilityIntent{Node: n.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: text}); err != nil {
		h.t.Fatal(err)
	}
	h.frame(h.last)
}

func (h *harness) assertReply(num int, request state.RequestKey, expected string) {
	h.t.Helper()
	answers := h.answers()
	if len(answers) != num || answers[num-1].Request != request {
		h.t.Fatalf("expected %d responses on the original request, received %d", num, len(answers))
	}
	got, want := answers[num-1].Result.Clone(), jsontext.Value(expected)
	if err := got.Canonicalize(); err != nil {
		h.t.Fatal(err)
	}
	if err := want.Canonicalize(); err != nil {
		h.t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		h.t.Error("wrong picks, text, skip or associated notes in structured reply")
	}
}

func (h *harness) assertTime(left string) {
	h.t.Helper()
	if !h.shows(left+" left") || !h.showsExactly("Recommendations apply at timeout") {
		h.t.Fatalf("missing %s countdown or timeout consequence", left)
	}
}

func TestAskNativeOnlyExplicitRecommendationsAndFocusedPreview(t *testing.T) {
	h := newHarness(t)
	h.offer(clientBatch(t))
	h.frame(h.last)
	h.frame(h.last)
	h.assertTime("4:12")
	first := h.ax.Find(t, "Memory", platform.RoleRadioButton)
	second := h.ax.Find(t, "Disk", platform.RoleRadioButton)
	if first.Checked || strings.Contains(first.Description, "Recommended") || !second.Checked || !strings.Contains(second.Description, "Recommended") {
		t.Fatal("focus or position overrode explicit recommendations")
	}
	if h.shows("Retention") || !h.showsExactly("Choose where to keep this draft.") {
		t.Fatal("wrong question page or missing context")
	}
	h.checkFocusedPreview(first, second)
}

func (h *harness) checkFocusedPreview(first, second platform.SemanticNode) {
	h.t.Helper()
	t := h.t
	h.press(key.NameDownArrow)
	h.frame(h.last)
	h.frame(h.last)
	if h.ax.Tree.Snapshot().Focus() != first.ID || h.ax.Find(t, "Memory", platform.RoleRadioButton).Checked || h.shows("drafts/current.txt") {
		t.Fatal("arrow selected the focused option or left the wrong preview")
	}
	h.press(key.NameDownArrow)
	h.frame(h.last)
	h.frame(h.last)
	if h.ax.Tree.Snapshot().Focus() != second.ID || !h.shows("drafts/current.txt") {
		t.Fatal("preview did not follow focus")
	}
	h.press(key.NameUpArrow)
	h.frame(h.last)
	h.press(key.NameSpace)
	h.frame(h.last)
	if !h.ax.Find(t, "Memory", platform.RoleRadioButton).Checked || h.ax.Find(t, "Disk", platform.RoleRadioButton).Checked || len(h.answers()) != 0 {
		t.Fatal("Space did not select exactly the focused radio without sending")
	}
}

func (h *harness) assertNumberDefault() {
	h.t.Helper()
	t := h.t
	value := h.ax.Find(t, "Number for Retention", platform.RoleTextField)
	if value.Value != "7" || value.Placeholder != "Days" || !h.shows("Recommended") {
		t.Fatal("editor omitted recommendation or placeholder")
	}
}

func TestAskNativeReviewEditsKeepOtherAndOnlyPickedNotes(t *testing.T) {
	h := newHarness(t)
	r := h.offer(clientBatch(t))
	h.frame(h.last)
	h.replace("Note for Disk", "local note")
	h.action("Next")
	h.assertTime("4:12")
	h.assertNumberDefault()
	h.action("Next")
	h.action("Review")
	if h.showsExactly("Submit") || len(h.answers()) != 0 {
		t.Fatal("unanswered question was silently skipped")
	}
	h.step("Archive", semantic.CheckBox)
	h.step("Local", semantic.CheckBox)
	h.replace("Note for Archive", "archive note")
	h.replace("Other answer for Copies", " Local\r\n")
	h.replace("Note for Copies", "keep both")
	h.action("Review")
	h.assertTime("4:12")
	if len(h.answers()) != 0 || !h.shows("archive note") || !h.shows("keep both") || !h.shows("Recommendation") {
		t.Fatal("review submitted or hid notes and recommendations")
	}
	h.action("Edit Storage")
	h.step("Memory", semantic.RadioButton)
	h.action("Next")
	h.replace("Number for Retention", "3.0")
	h.action("Next")
	h.action("Review")
	h.action("Submit")
	h.assertReply(1, r.Key, `{"answers":{"q1":{"picks":["o1"]},"q2":{"text":"3.0"},"q3":{"picks":["o1","o2"],"other":" Local\n","note":"keep both","optionNotes":{"o2":"archive note"}}}}`)
}

func TestAskNativeSkipRetainsNoteAndDirtyDismissalNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	r := h.offer(offer)
	h.frame(h.last)
	h.replace("Note for Storage", "not today")
	h.action("Skip")
	if !h.shows("Skipped") || !h.shows("not today") || len(h.answers()) != 0 {
		t.Fatal("Skip must review the skipped question with its note")
	}
	h.action("Dismiss")
	if len(h.answers()) != 0 {
		t.Fatal("dirty dismissal lost a note without confirmation")
	}
	h.action("Keep editing")
	h.action("Submit")
	h.assertReply(1, r.Key, `{"answers":{"q1":{"note":"not today"}}}`)
	h = newHarness(t)
	r = h.offer(offer)
	h.frame(h.last)
	h.replace("Other answer for Storage", "Disk")
	h.action("Dismiss")
	h.action("Confirm dismissal")
	h.assertReply(1, r.Key, `{"answers":{}}`)
}

func TestAskNativeBooleanFalseRequiresChoiceThenReview(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	q := &offer.Questions[0]
	q.Input, q.IsOther, q.Default = "boolean", false, &rpc.QuestionDefault{}
	r := h.offer(offer)
	h.frame(h.last)
	if h.must("Memory", semantic.RadioButton).Desc.Selected || h.must("Disk", semantic.RadioButton).Desc.Selected || h.shows("Other answer") {
		t.Fatal("unmarked boolean defaulted to a verdict or offered Other")
	}
	h.action("Review")
	if h.showsExactly("Submit") {
		t.Fatal("unanswered boolean advanced without Skip")
	}
	h.step("Disk", semantic.RadioButton)
	h.action("Review")
	h.press(key.NameReturn)
	h.frame(h.last)
	if !h.shows("Disk") || len(h.answers()) != 0 {
		t.Fatal("unfocused Return submitted the review or false was treated as empty")
	}
	h.action("Submit")
	h.assertReply(1, r.Key, `{"answers":{"q1":{"picks":["o2"]}}}`)
}

func TestAskNativeSavedDraftAndDeadlineAfterFieldCorrection(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	r := h.offer(offer)
	h.frame(h.last)
	h.replace("Note for Disk", "retain")
	h.action("Review")
	h.action("Submit")
	h.assertTime("4:12")
	if !h.shows("Answer sent") || h.shows("retain") {
		t.Fatal("sent card omitted its pending state or exposed local text")
	}
	h.press(key.NameReturn)
	h.press(key.NameEscape)
	h.frame(h.last)
	h.assertReply(1, r.Key, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"retain"}}}}`)
	h.now = h.now.Add(30 * time.Second)
	r.Warning = &state.AnswerWarning{Message: "Shorten the note.", Reason: "invalid_answer", Field: "answers.q1.optionNotes.o2"}
	h.last = sceneWith(thread(r))
	h.frame(h.last)
	h.frame(h.last)
	h.assertTime("3:42")
	n := h.ax.Find(t, "Note for Disk", platform.RoleTextField)
	if n.Value != "retain" || h.ax.Tree.Snapshot().Focus() != n.ID || !strings.Contains(n.Description, "Shorten") {
		t.Fatal("correction did not focus the exact field with its retained text and reason")
	}
	h.replace("Note for Disk", "new")
	h.action("Review")
	h.action("Submit")
	h.frame(h.last)
	if !h.shows("Answer sent") {
		t.Fatal("the same warning unlocked a second submission")
	}
	h.assertReply(2, r.Key, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"new"}}}}`)
}

func (h *harness) oneSecondAsk() state.RequestView {
	h.t.Helper()
	offer := clientBatch(h.t)
	offer.Questions = offer.Questions[:1]
	offer.ServerTime = offer.ExpiresAt - 1000
	r := h.offer(offer)
	h.frame(h.last)
	return r
}

func (h *harness) assertAskWaiting(heading string) {
	h.t.Helper()
	h.assertTime("0:00")
	n := h.ax.Find(h.t, heading, platform.RoleHeading)
	if !h.shows("Waiting for dalgona") || !strings.Contains(n.Description, "Waiting for dalgona") || !strings.Contains(n.Description, "0:00") {
		h.t.Fatal("the dock and accessibility heading must both show zero and wait for the host")
	}
	h.assertWaitingControls()
}

func (h *harness) assertWaitingControls() {
	h.t.Helper()
	for _, node := range h.ax.Nodes {
		if node.Action != "" && !node.Disabled {
			h.t.Errorf("%s still offers %s while waiting for the host", node.Name, node.Action)
		}
		if node.Role == platform.RoleButton {
			desc := h.must(node.Name, semantic.Button).Desc
			if !desc.Disabled || !strings.Contains(desc.Description, "Waiting for dalgona") {
				h.t.Errorf("%s lost the disabled state or reason: %+v", node.Name, desc)
			}
		}
	}
}

func TestAskNativeSubmitUsesDispatchFrameDeadline(t *testing.T) {
	for _, input := range []struct {
		name  string
		queue func(*harness)
	}{
		{"pointer", func(h *harness) { h.click("Submit", semantic.Button) }},
		{"keyboard", func(h *harness) {
			h.tabUntil("Submit")
			h.press(key.NameReturn)
		}},
		{"accessibility", func(h *harness) {
			n := h.ax.Find(h.t, "Submit", platform.RoleButton)
			if err := h.ax.Tree.Request(platform.AccessibilityIntent{Node: n.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionActivate}); err != nil {
				h.t.Fatal(err)
			}
		}},
	} {
		for _, elapsed := range []time.Duration{time.Second - time.Nanosecond, time.Second, 2 * time.Second} {
			t.Run(input.name+"/"+elapsed.String(), func(t *testing.T) {
				h := newHarness(t)
				r := h.oneSecondAsk()
				h.replace("Note for Disk", "retain")
				h.action("Review")
				h.frame(h.last)
				input.queue(h)
				h.now = r.ReceivedAt.Add(elapsed - 16*time.Millisecond)
				h.frame(h.last)
				h.frame(h.last)
				h.assertSubmitAt(r.Key, elapsed)
			})
		}
	}
}

func (h *harness) assertSubmitAt(request state.RequestKey, elapsed time.Duration) {
	h.t.Helper()
	if elapsed < time.Second {
		h.assertReply(1, request, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"retain"}}}}`)
		if !h.shows("Answer sent") || h.shows("retain") {
			h.t.Fatal("the deadline replaced a pending submission or exposed its note")
		}
		return
	}
	if len(h.submitted) != 0 || !h.shows("retain") {
		h.t.Fatal("a stale Submit sent or discarded the draft")
	}
	h.assertAskWaiting("Review")
}

func TestAskNativeDeadlineBlocksEscapeAndConfirmedDismissal(t *testing.T) {
	for _, action := range []string{"Escape", "Confirm dismissal"} {
		t.Run(action, func(t *testing.T) {
			h := newHarness(t)
			r := h.oneSecondAsk()
			h.frame(h.last)
			if action == "Escape" {
				h.press(key.NameEscape)
			} else {
				h.replace("Note for Storage", "unsent")
				h.action("Dismiss")
				h.click(action, semantic.Button)
			}
			h.now = r.ReceivedAt.Add(time.Second - 16*time.Millisecond)
			h.frame(h.last)
			if len(h.submitted) != 0 {
				t.Fatal("dismissal at the deadline sent an answer")
			}
			h.assertAskWaiting("Storage")
			if action != "Escape" && h.ax.Find(t, "Note for Storage", platform.RoleTextField).Value != "unsent" {
				t.Fatal("the unconfirmed note disappeared at zero")
			}
		})
	}
}

func TestAskNativeQueueTimeDoesNotAuthorizeTimeoutOrInventWinner(t *testing.T) {
	h := newHarness(t)
	r := h.offer(clientBatch(t))
	blocker := request("older", methodPermission, 0, permissionParams)
	h.frame(sceneWith(thread(blocker, r)))
	if !h.shows("4:12 left") || !h.showsExactly("Allow workspace access?") {
		t.Fatal("queued deadline absent or question displaced approval")
	}
	h.now = h.now.Add(2 * time.Minute)
	h.frame(h.last)
	h.assertTime("2:12")
	h.replace("Other answer for Storage", "unsent")
	h.now = h.now.Add(3 * time.Minute)
	h.frame(h.last)
	h.assertTime("0:00")
	if len(h.submitted) != 0 || h.ax.Find(t, "Other answer for Storage", platform.RoleTextField).Value != "unsent" {
		t.Fatal("elapsed local timer submitted or cleared an unanswered card")
	}
	h.checkRemoteResolution(r)
}

func (h *harness) checkRemoteResolution(r state.RequestView) {
	h.t.Helper()
	t := h.t
	gone := thread()
	gone.Resolved = []state.ResolvedRequest{{Key: r.Key, Method: methodQuestion, Resolution: "answered"}}
	h.frame(sceneWith(gone))
	last := h.announced[len(h.announced)-1]
	if h.dock.Showing() || !h.dock.FocusReleased() || strings.Contains(last.Text, "another window") || strings.Contains(last.Text, "unsent") || last.Kind != platform.AnnounceCompletion {
		t.Fatal("resolution did not close and release focus neutrally")
	}
}

func TestAskNativeIMEAndEscapeKeepMultilineDraftPrivate(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = []rpc.ToolRequestUserInputQuestion{{ID: "q1", Header: "Details", Question: "What changed?", Input: "textarea", Default: &rpc.QuestionDefault{}}}
	r := h.offer(offer)
	h.frame(h.last)
	h.step("Long text for Details", semantic.Editor)
	h.ime.composition("하")
	h.frame(h.last)
	h.press(key.NameEscape)
	h.press(key.NameReturn)
	h.frame(h.last)
	h.ime.result("한")
	h.frame(h.last)
	h.press(key.NameReturn)
	h.frame(h.last)
	h.ime.insert("e\u0301")
	h.frame(h.last)
	h.press(key.NameDeleteBackward)
	h.frame(h.last)
	h.press(key.NameEscape)
	h.frame(h.last)
	h.frame(h.last)
	n := h.ax.Find(t, "Long text for Details", platform.RoleTextField)
	if len(h.submitted) != 0 || n.Value != "한\n" || h.ax.Tree.Snapshot().Focus() == n.ID {
		t.Fatal("IME composition, grapheme deletion or Escape corrupted a private draft")
	}
	h.press(key.NameEscape)
	h.frame(h.last)
	if len(h.submitted) != 0 || !h.showsExactly("Keep editing") {
		t.Fatal("Escape discarded typed text")
	}
	h.action("Keep editing")
	h.action("Review")
	h.action("Submit")
	h.assertReply(1, r.Key, `{"answers":{"q1":{"text":"한\n"}}}`)
}

func TestAskNativeQueuedHeadingAtLargeText(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(320, 320), 2, true
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	r := h.offer(offer)
	h.last = sceneWith(thread(r, request("second", methodPermission, 2, permissionParams)))
	h.frame(h.last)
	h.frame(h.last)
	h.assertTime("4:12")
	const kicker = "Question required · 1 of 2 · on box"
	const progress = "1 of 1 · 4:12 left"
	heading := h.ax.Find(t, "Storage", platform.RoleHeading)
	if !strings.Contains(heading.Description, kicker) || !strings.Contains(heading.Description, progress) {
		t.Fatalf("heading lost queue identity or page progress: %q", heading.Description)
	}
	for _, text := range []string{kicker, progress} {
		b := h.must(text, semantic.Unknown).Desc.Bounds
		if b.Empty() || !b.In(image.Rectangle{Max: h.size}) {
			t.Fatalf("%q outside the minimum viewport: %v", text, b)
		}
	}
	action := h.must("Review", semantic.Button).Desc.Bounds
	if action.Dy() < 48 || !action.In(image.Rectangle{Max: h.size}) || action.Min.Y <= heading.Bounds.Max.Y {
		t.Fatalf("no room for the question and Review between %v and %v", heading.Bounds, action)
	}
}

func TestAskNativeLargeTextKeyboardAndPrimaryStayReachable(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(320, 320), 2, true
	h.offer(clientBatch(t))
	h.frame(h.last)
	h.frame(h.last)
	h.press(key.NameTab)
	h.frame(h.last)
	h.frame(h.last)
	r := h.ax.Find(t, "Memory", platform.RoleRadioButton)
	if r.ID != h.ax.Tree.Snapshot().Focus() || r.Bounds.Empty() {
		t.Fatal("keyboard focus did not reveal first choice at minimum width")
	}
	for _, label := range []string{"Next", "Next", "Review", "Submit"} {
		h.assertTime("4:12")
		bounds := h.must(label, semantic.Button).Desc.Bounds
		if !bounds.In(image.Rectangle{Max: h.size}) || bounds.Dy() < 48 {
			t.Fatalf("%s primary control outside the minimum dock: %v", label, bounds)
		}
		if label == "Review" {
			h.press(key.NameDownArrow)
			h.frame(h.last)
			h.frame(h.last)
			h.press(key.NameSpace)
			h.frame(h.last)
		}
		h.action(label)
		h.frame(h.last)
	}
	h.assertTime("4:12")
	if !h.shows("Answer sent") || len(h.answers()) != 1 {
		t.Fatal("minimum dock did not complete review and submission")
	}
}

func TestAskNativeCompactDockKeepsFocusedValueAndPrimaryVisible(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(320, 320), 2, true
	h.offer(clientBatch(t))
	h.frame(h.last)
	h.action("Next")
	h.frame(h.last)
	h.tabUntil("Number for Retention")
	field := h.ax.Find(t, "Number for Retention", platform.RoleTextField)
	primary := h.must("Next", semantic.Button).Desc.Bounds
	clock := h.must("2 of 3 · 4:12 left", semantic.Unknown).Desc.Bounds
	for _, size := range []image.Point{image.Pt(320, 240), image.Pt(288, 176)} {
		h.size = size
		h.frame(h.last)
		h.frame(h.last)
		editor := h.ax.Find(t, field.Name, field.Role)
		h.assertCompactQuestion(editor, field.Bounds.Dy(), primary.Dy(), clock.Dy())
		if editor.Value != "7" {
			t.Fatal("resizing the question lost the recommended value")
		}
	}
	h.tabUntil("Next")
	h.press(key.NameReturn)
	h.frame(h.last)
	h.frame(h.last)
	if !h.shows("3 of 3 · 4:12 left") || !h.showsExactly("Question required · on box") || len(h.answers()) != 0 {
		t.Fatal("advancing in the compact dock lost the endpoint, page, or clock, or sent the draft")
	}
}

func (h *harness) assertCompactQuestion(editor platform.SemanticNode, fieldHeight, actionHeight, clockHeight int) {
	h.t.Helper()
	if editor.ID != h.ax.Tree.Snapshot().Focus() || editor.Bounds.Dy() < fieldHeight {
		h.t.Fatalf("focused value clipped or lost at %v: %v, want full height %d", h.size, editor.Bounds, fieldHeight)
	}
	action := h.must("Next", semantic.Button).Desc
	clock := h.must("2 of 3 · 4:12 left", semantic.Unknown).Desc.Bounds
	if action.Disabled || action.Bounds.Dy() < actionHeight || !action.Bounds.In(image.Rectangle{Max: h.size}) {
		h.t.Fatalf("primary unavailable at %v: %v", h.size, action.Bounds)
	}
	if clock.Dy() < clockHeight || clock.Max.Y > editor.Bounds.Min.Y || editor.Bounds.Max.Y > action.Bounds.Min.Y {
		h.t.Fatalf("clock, value and action overlap or clip at %v: %v, %v, %v", h.size, clock, editor.Bounds, action.Bounds)
	}
}

func TestAskNativeCompactDockKeepsMultilineValueInsideFocusedField(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(288, 160), 2, true
	h.offer(clientBatch(t))
	h.frame(h.last)
	h.frame(h.last)
	const name = "Note for Disk"
	h.tabUntil(name)
	const note = "first\nsecond\nthird"
	h.ime.insert(note)
	h.frame(h.last)
	h.frame(h.last)
	field := h.ax.Find(t, name, platform.RoleTextField)
	value := h.must(name, semantic.Editor).Desc.Bounds
	if field.ID != h.ax.Tree.Snapshot().Focus() || field.Value != note {
		t.Fatal("typing a multiline note lost the value or its focus")
	}
	if value.Empty() || !value.In(field.Bounds) || value.Max.Y >= field.Bounds.Max.Y {
		t.Fatalf("the visible field %v cuts off the editor %v", field.Bounds, value)
	}
}

func TestAskNativeCompactTimeoutRetainsVisibleWaitAndDisablesReview(t *testing.T) {
	h := newHarness(t)
	h.textScale, h.still = 2, true
	r := h.oneSecondAsk()
	h.replace("Note for Disk", "keep")
	h.size = image.Pt(288, 320)
	h.now = r.ReceivedAt.Add(time.Second)
	h.frame(h.last)
	const waiting = "Waiting for dalgona · 0:00 left"
	full := h.must(waiting, semantic.Unknown).Desc.Bounds
	h.size.Y = 192
	h.frame(h.last)
	clock := h.must(waiting, semantic.Unknown).Desc.Bounds
	review := h.must("Review", semantic.Button).Desc
	if clock.Dy() < full.Dy() || !review.Disabled || review.Bounds.Dy() < 48 || !review.Bounds.In(image.Rectangle{Max: h.size}) || clock.Max.Y >= review.Bounds.Min.Y {
		t.Fatalf("compact waiting state clipped or enabled: clock %v, Review %v", clock, review)
	}
	h.click("Review", semantic.Button)
	h.frame(h.last)
	h.size.Y = 2400
	h.frame(h.last)
	if len(h.answers()) != 0 || h.ax.Find(t, "Note for Disk", platform.RoleTextField).Value != "keep" {
		t.Fatal("the compact waiting card dropped or sent the note")
	}
}

func TestAskNativeKeyboardWalkRevealsEditorsAndOnlyFocusedSubmitSends(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(320, 320), 2, true
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	r := h.offer(offer)
	h.frame(h.last)
	h.frame(h.last)
	h.tabUntil("Note for Disk")
	h.ime.insert("one")
	h.frame(h.last)
	h.tabUntil("Review")
	h.press(key.NameReturn)
	h.frame(h.last)
	h.frame(h.last)
	if len(h.answers()) != 0 || !h.showsExactly("Submit") {
		t.Fatal("Review did not stop before submission")
	}
	h.tabUntil("Submit")
	h.press(key.NameReturn)
	h.frame(h.last)
	h.assertReply(1, r.Key, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"one"}}}}`)
}

func (h *harness) tabUntil(name string) {
	h.t.Helper()
	for range 16 {
		h.press(key.NameTab)
		h.frame(h.last)
		h.frame(h.last)
		snapshot := h.ax.Tree.Snapshot()
		n, ok := snapshot.Node(snapshot.Focus())
		if !ok || n.Bounds.Empty() {
			h.t.Fatalf("keyboard lost visible focus en route to %s", name)
		}
		if n.Name == name {
			return
		}
	}
	h.t.Fatalf("could not Tab to %s", name)
}
