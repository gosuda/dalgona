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
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestAskNativeEditorBoundsAndSpelling(t *testing.T) {
	for _, tc := range []struct {
		input, name, valid string
		invalid            []string
	}{
		{"range", "Range", "1.0e+1", []string{"0.9", "31", "NaN", "+2"}},
		{"number", "Number", "30.0", []string{"3e999", "Infinity", "02", "31", correctionValue(t, "/invalid/answers/q1/text")}},
		{"date", "Date", "2024-02-29", []string{"2025-02-29", "2024-2-1"}},
		{"text", "Text", "  ", nil},
		{"email", "Email", "not an address", nil},
		{"url", "URL", "not a link", nil},
	} {
		t.Run(tc.input, func(t *testing.T) {
			h := newHarness(t)
			offer := clientBatch(t)
			q := rpc.ToolRequestUserInputQuestion{ID: "q1", Header: "Input", Question: "Which value?", Input: tc.input, Default: &rpc.QuestionDefault{}}
			if tc.input == "range" || tc.input == "number" {
				q.Min, q.Max = new(1.0), new(30.0)
			}
			offer.Questions = []rpc.ToolRequestUserInputQuestion{q}
			r := h.offer(offer)
			h.frame(h.last)
			name := tc.name + " for Input"
			for _, value := range tc.invalid {
				h.replace(name, value)
				h.action("Review")
				if h.showsExactly("Submit") || h.ax.Find(t, name, platform.RoleTextField).Description == "" {
					t.Fatal("invalid input left the page or omitted the field reason")
				}
			}
			h.replace(name, tc.valid)
			h.action("Review")
			h.action("Submit")
			h.assertReply(1, r.Key, `{"answers":{"q1":{"text":"`+tc.valid+`"}}}`)
		})
	}
}

func TestAskNativeIdentityNeverComesFromLabelOrOther(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	offer.Questions = offer.Questions[:1]
	q := &offer.Questions[0]
	q.Options[0].Label = "<Disk>"
	q.Options[1].Label = "<Disk>\u200b"
	r := h.offer(offer)
	h.frame(h.last)
	if h.must("<U+003C>Disk>", semantic.RadioButton).Desc.Selected || !h.must("<U+003C>Disk><U+200B>", semantic.RadioButton).Desc.Selected {
		t.Fatal("distinct labels lost the second option recommendation")
	}
	h.replace("Other answer for Storage", "<Disk>")
	h.action("Review")
	h.action("Submit")
	h.assertReply(1, r.Key, `{"answers":{"q1":{"other":"<Disk>"}}}`)
}

func TestAskNativeLostTransportDropsDraftAndReplayedOfferUsesHostClock(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	r := h.offer(offer)
	h.frame(h.last)
	h.replace("Other answer for Storage", "edit")
	offline := thread(r)
	offline.Offline, offline.Live = true, false
	h.frame(sceneWith(offline))
	if h.dock.Showing() || len(h.submitted) != 0 {
		t.Fatal("offline request stayed active")
	}
	h.now = h.now.Add(time.Minute)
	offer.ServerTime += 90000
	r = h.offer(offer)
	replay := thread(r)
	replay.Link.Generation++
	h.frame(sceneWith(replay))
	h.assertTime("2:42")
	if h.ax.Find(t, "Other answer for Storage", platform.RoleTextField).Value != "" || !h.must("Disk", semantic.RadioButton).Desc.Selected {
		t.Fatal("a different transport inherited a private draft")
	}
	h.last = sceneWith(replay)
	h.action("Next")
	h.action("Next")
	h.action("Skip")
	h.action("Submit")
	if got := h.onlyAnswer(); got.Link != replay.Link || got.Request != r.Key {
		t.Fatalf("Submit used %v on %v, want %v on %v", got.Request, got.Link, r.Key, replay.Link)
	}
}

func TestAskNativeNoApprovalOrAnswerFromComposerOrModal(t *testing.T) {
	h := newHarness(t)
	h.offer(clientBatch(t))
	h.textInputFocused = true
	h.frame(h.last)
	h.frame(h.last)
	if h.ax.Tree.Snapshot().Focus() != "" {
		t.Fatal("a model offer stole focus from an editor")
	}
	h.textInputFocused = false
	h.step("Note for Storage", semantic.Editor)
	h.ime.insert("y")
	h.frame(h.last)
	h.pressMod(key.NameReturn, key.ModShortcut)
	h.frame(h.last)
	h.modal = true
	h.action("Next")
	if !h.showsExactly("Storage") || len(h.submitted) > 0 {
		t.Fatal("an editor or modal dispatched a decision")
	}
}

func TestAskNativePeerAnswerRetainsEditorFocusUntilResolution(t *testing.T) {
	h := newHarness(t)
	r := h.offer(clientBatch(t))
	h.frame(h.last)
	h.step("Note for Storage", semantic.Editor)
	h.ime.composition("하")
	h.frame(h.last)
	editor := h.ax.Find(t, "Note for Storage", platform.RoleTextField)
	if h.ax.Tree.Snapshot().Focus() != editor.ID {
		t.Fatal("the note did not own focus before the peer answered")
	}
	r.Answered, r.Actionable = true, false
	h.textInputFocused = true
	h.frame(sceneWith(thread(r)))
	h.textInputFocused = false
	h.frame(sceneWith(thread(r)))
	focus := h.ax.Tree.Snapshot()
	heading, ok := focus.Node(focus.Focus())
	if !ok || heading.Role != platform.RoleHeading || !strings.Contains(heading.Description, "Answer sent") {
		t.Fatal("the pending heading did not inherit editor focus")
	}
	if len(h.submitted) != 0 || h.shows("하") {
		t.Fatal("the peer answer exposed or submitted a preedit")
	}
	h.checkRemoteResolution(r)
	if h.dock.FocusReleased() {
		t.Fatal("the dock released focus twice")
	}
}

func TestAskNativePeerAnswerDoesNotTakeExternalFocus(t *testing.T) {
	for _, owner := range []string{"composer", "modal"} {
		t.Run(owner, func(t *testing.T) {
			h := newHarness(t)
			r := h.offer(clientBatch(t))
			h.textInputFocused = owner == "composer"
			h.frame(h.last)
			if owner == "modal" {
				h.step("Note for Storage", semantic.Editor)
				h.frame(h.last)
				h.modal = true
			}
			r.Answered, r.Actionable = true, false
			pending := sceneWith(thread(r))
			h.frame(pending)
			h.textInputFocused, h.modal = false, false
			h.frame(pending)
			h.frame(pending)
			if h.ax.Tree.Snapshot().Focus() != "" {
				t.Fatal("the pending heading stole focus")
			}
			h.frame(sceneWith(thread()))
			if h.dock.FocusReleased() {
				t.Fatal("the dock tried to restore focus it did not own")
			}
		})
	}
}

func TestAskNativeCorrectionRevealsFieldWithoutTakingExternalFocus(t *testing.T) {
	for _, owner := range []string{"composer", "modal"} {
		t.Run(owner, func(t *testing.T) {
			h := newHarness(t)
			offer := clientBatch(t)
			offer.Questions = offer.Questions[:1]
			r := h.offer(offer)
			h.frame(h.last)
			h.replace("Note for Storage", "retain")
			h.action("Review")
			h.action("Submit")
			h.router.Source().Execute(key.FocusCmd{})
			h.textInputFocused, h.modal = owner == "composer", owner == "modal"
			h.size = image.Pt(320, 260)
			h.frame(h.last)
			r.Warning = &state.AnswerWarning{Field: "answers.q1.note", Message: "Shorten the note.", Reason: "invalid_answer"}
			h.last = sceneWith(thread(r))
			h.frame(h.last)
			h.frame(h.last)
			n := h.ax.Find(t, "Note for Storage", platform.RoleTextField)
			if n.Value != "retain" || !strings.Contains(n.Description, "Shorten the note.") || n.Bounds.Empty() || h.ax.Tree.Snapshot().Focus() != "" {
				t.Fatalf("%s correction lost the visible note or took focus: bounds %v, focus %q", owner, n.Bounds, h.ax.Tree.Snapshot().Focus())
			}
			h.assertExternalBatchCorrection(r)
		})
	}
}

func (h *harness) assertExternalBatchCorrection(r state.RequestView) {
	h.t.Helper()
	r.Warning = &state.AnswerWarning{Field: "answers", Message: "Check all answers.", Reason: "invalid_answer"}
	h.last = sceneWith(thread(r))
	h.frame(h.last)
	h.frame(h.last)
	if !h.showsExactly("Check all answers.") || h.ax.Tree.Snapshot().Focus() != "" {
		h.t.Fatal("the batch warning did not reset Review to the top without taking focus")
	}
	h.textInputFocused, h.modal = false, false
	h.frame(h.last)
	h.frame(h.last)
	if h.ax.Tree.Snapshot().Focus() != "" || len(h.answers()) != 1 {
		h.t.Fatal("an external correction deferred a focus request or resubmitted the answer")
	}
}

func correctionValue(t *testing.T, path jsontext.Pointer) string {
	t.Helper()
	data, err := os.ReadFile("../../../dal/tool/ask/testdata/transitions/correction.json")
	if err != nil {
		t.Fatal(err)
	}
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		token, err := d.ReadToken()
		if err != nil {
			t.Fatalf("missing correction input %q: %v", path, err)
		}
		if d.StackPointer() == path && token.Kind() == jsontext.KindString {
			value, err := rpc.ReadString(d)
			if err != nil {
				t.Fatalf("expected string in %s: %v", path, err)
			}
			return value
		}
	}
}

func TestAskNativeLateCorrectionWaitsForHostWithoutReopening(t *testing.T) {
	h := newHarness(t)
	h.still = true
	r := h.oneSecondAsk()
	h.replace("Note for Disk", "keep")
	h.action("Review")
	h.action("Submit")
	r.Warning = &state.AnswerWarning{Field: "answers", Message: "Shorten the answer.", Reason: "invalid_answer"}
	h.last = sceneWith(thread(r))
	h.now = r.ReceivedAt.Add(time.Second)
	h.frame(h.last)
	h.frame(h.last)
	h.click("Submit", semantic.Button)
	h.frame(h.last)
	h.assertReply(1, r.Key, `{"answers":{"q1":{"picks":["o2"],"optionNotes":{"o2":"keep"}}}}`)
	h.assertAskWaiting("Review")
	if !h.shows("Shorten the answer.") || !h.shows("keep") || h.shows("Answer sent") {
		t.Fatal("the rejected answer lost its warning or note, or was still marked sent")
	}
	_, _ = h.router.WakeupTime()
	h.frame(h.last)
	if wake, ok := h.router.WakeupTime(); ok {
		t.Fatalf("settled countdown requested a redraw at %v", wake)
	}
}

func TestAskNativeCorrectionReopensExactNumberAndBatch(t *testing.T) {
	h := newHarness(t)
	offer := clientBatch(t)
	q := offer.Questions[1]
	q.ID = "q1"
	offer.Questions = []rpc.ToolRequestUserInputQuestion{q}
	r := h.offer(offer)
	h.frame(h.last)
	h.action("Review")
	h.action("Submit")
	r.Warning = &state.AnswerWarning{Field: "answers.q1.text", Message: "Check the day count.", Reason: "invalid_answer"}
	h.last = sceneWith(thread(r))
	h.frame(h.last)
	h.frame(h.last)
	n := h.ax.Find(t, "Number for Retention", platform.RoleTextField)
	if n.Value != "7" || h.ax.Tree.Snapshot().Focus() != n.ID || !strings.Contains(n.Description, "day count") {
		t.Fatal("the rejected number did not resume at the exact field")
	}
	h.replace("Number for Retention", correctionValue(t, "/correction/answers/q1/text"))
	h.action("Review")
	h.action("Submit")
	r.Warning = &state.AnswerWarning{Field: "answers", Message: "Shorten the answer.", Reason: "invalid_answer"}
	h.last = sceneWith(thread(r))
	h.frame(h.last)
	if !h.shows("Shorten the answer.") || !h.showsExactly("Edit Retention") {
		t.Fatal("a whole-batch correction did not reopen editable Review")
	}
	h.action("Submit")
	h.assertReply(3, r.Key, `{"answers":{"q1":{"text":"3.0"}}}`)
}
