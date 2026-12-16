//go:build gui

package decisions

import (
	"fmt"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	answerField = "Long text for Release"
	draft       = "  Winter\npreview  "
)

func prompt(questions ...rpc.ToolRequestUserInputQuestion) rpc.ToolRequestUserInputParams {
	return rpc.ToolRequestUserInputParams{
		ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: itemID, IsBlocking: true, Questions: questions,
		ServerTime: guitest.BaseUnix * 1000, ExpiresAt: (guitest.BaseUnix + 300) * 1000,
	}
}

func questions() []cases.Case {
	choice := rpc.ToolRequestUserInputQuestion{
		ID: "q1", Header: "Target", Question: "Which platform should we build?", IsOther: true, Default: &rpc.QuestionDefault{},
		Options: []rpc.ToolRequestUserInputOption{
			{ID: "o1", Label: "Linux", Description: "Build the desktop package.", Preview: "GOOS=linux"},
			{ID: "o2", Label: "Windows", Description: "Build the installer.", Preview: "GOOS=windows"},
		},
	}
	single := card{
		component: 16, name: "choice", method: questionMethod, title: "Answer this question",
		params: prompt(choice), actions: []string{"Review", "Skip", "Dismiss"},
	}
	recommended := single
	choice.Default = &rpc.QuestionDefault{Picks: []string{"o1"}}
	recommended.params = prompt(choice)
	choice.Default, choice.MultiSelect = &rpc.QuestionDefault{}, true
	multi := single
	multi.name, multi.params = "multiple", prompt(choice)
	text := single
	text.name, text.params = "text", prompt(rpc.ToolRequestUserInputQuestion{
		ID: "q1", Header: "Release", Question: "What should the release be called?", Input: "textarea", Default: &rpc.QuestionDefault{},
	})
	long := single
	long.name, long.title, long.params = "long-form", "Answer these questions", longForm()
	long.actions = []string{"Next", "Skip", "Dismiss"}
	return []cases.Case{
		single.scene("arrival", nil), single.scene("focused", focusChoice),
		recommended.scene("supplied-default", suppliedDefault),
		single.scene("preselected", selectLinux), single.scene("changed", changeTarget),
		multi.scene("dirty", chooseSeveral), multi.scene("sent", submitSeveral),
		text.scene("arrival", nil), text.scene("typed", typeAnswer), text.scene("rejected", rejectLongEdit),
		long.scene("arrival", nil), long.scene("scrolled", scrollToEnd),
		text.scene("sent", submitText), text.scene("correction", correction), text.scene("corrected", correctAnswer),
		text.scene("skipped", skipAnswer), text.scene("dismissed", shortcut(key.NameEscape, `{"answers":{}}`)),
		text.scene("confirmed", confirmAnswer),
		text.scene("another-window", resolved("answered", "Question resolved as answered")),
		text.scene("timeout", timeout),
		text.scene("closed", resolved("interrupted", "Question closed: the turn was interrupted")),
	}
}

func focusChoice(t *testing.T, r *guitest.Rig) {
	linux := r.Access.Find(t, "Linux", platform.RoleRadioButton)
	windows := r.Access.Find(t, "Windows", platform.RoleRadioButton)
	if linux.Checked || windows.Checked || strings.Contains(linux.Description, "Recommended") || strings.Contains(windows.Description, "Recommended") {
		t.Fatal("option order supplied a selection or recommendation")
	}
	r.Access.Request(t, linux, platform.ActionFocus)
	require(t, r.Until("Linux radio focus", func() bool { return r.Access.Tree.Snapshot().Focus() == linux.ID }))
	if r.Access.Find(t, "Linux", platform.RoleRadioButton).Checked || r.Access.Find(t, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("focusing the question selected an answer")
	}
	if r.Access.Find(t, "Preview · Linux", platform.RoleCode).Value != "GOOS=linux" {
		t.Fatal("focus did not show the Linux preview")
	}
	unanswered(t, r)
}

func suppliedDefault(t *testing.T, r *guitest.Rig) {
	linux := r.Access.Find(t, "Linux", platform.RoleRadioButton)
	windows := r.Access.Find(t, "Windows", platform.RoleRadioButton)
	if linux.Disabled || !linux.Checked || !strings.HasPrefix(linux.Description, "Recommended.") || windows.Checked || strings.Contains(windows.Description, "Recommended") {
		t.Fatal("the supplied default did not recommend and select only Linux")
	}
	unanswered(t, r)
}

func selectLinux(t *testing.T, r *guitest.Rig) {
	focusChoice(t, r)
	require(t, r.Key(key.NameReturn, 0))
	if !r.Access.Find(t, "Linux", platform.RoleRadioButton).Checked || r.Access.Find(t, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("Enter did not select Linux alone")
	}
	unanswered(t, r)
}

func changeTarget(t *testing.T, r *guitest.Rig) {
	selectLinux(t, r)
	windows := r.Access.Find(t, "Windows", platform.RoleRadioButton)
	r.Access.Request(t, windows, platform.ActionFocus)
	require(t, r.Until("Windows radio focus", func() bool { return r.Access.Tree.Snapshot().Focus() == windows.ID }))
	r.Access.Request(t, windows, platform.ActionActivate)
	require(t, r.Advance(0))
	if r.Access.Find(t, "Linux", platform.RoleRadioButton).Checked || !r.Access.Find(t, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("changing the answer did not replace the previous choice")
	}
	unanswered(t, r)
}

func chooseSeveral(t *testing.T, r *guitest.Rig) {
	for _, name := range []string{"Windows", "Linux"} {
		r.Access.Request(t, r.Access.Find(t, name, platform.RoleCheckBox), platform.ActionActivate)
		require(t, r.Advance(0))
	}
	enter(t, r, "Other answer for Target", "  BSD  ")
	if !r.Access.Find(t, "Linux", platform.RoleCheckBox).Checked || !r.Access.Find(t, "Windows", platform.RoleCheckBox).Checked {
		t.Fatal("the other answer displaced a multiple choice")
	}
	unanswered(t, r)
}

func submitSeveral(t *testing.T, r *guitest.Rig) {
	chooseSeveral(t, r)
	submitReview(t, r, review{action: "Review", header: "Target", summary: "Edited\nLinux\nWindows\nOther:   BSD  ", reply: `{"answers":{"q1":{"picks":["o1","o2"],"other":"  BSD  "}}}`})
}

func enter(t *testing.T, r *guitest.Rig, name, text string) {
	t.Helper()
	field := r.Access.Find(t, name, platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Until("answer field focus", func() bool { return r.Access.Tree.Snapshot().Focus() == field.ID }))
	require(t, r.Input(key.EditEvent{Range: key.Range{End: len(field.Value)}, Text: text}))
	if got := r.Access.Find(t, name, platform.RoleTextField); got.Disabled || got.Value != text {
		t.Fatalf("%s has %q, disabled=%t; want %q", name, got.Value, got.Disabled, text)
	}
}

func typeAnswer(t *testing.T, r *guitest.Rig) {
	enter(t, r, answerField, draft)
	unanswered(t, r)
}

func rejectLongEdit(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	require(t, r.Input(key.EditEvent{Range: key.Range{End: len(draft)}, Text: strings.Repeat("界", 2001)}))
	field := r.Access.Find(t, answerField, platform.RoleTextField)
	if field.Value != draft || !strings.Contains(field.Description, "2001") || r.Access.Find(t, "Copy rejected text", platform.RoleButton).Disabled {
		t.Fatalf("rejected candidate lost the old answer or the recovery action: %+v", field)
	}
	unanswered(t, r)
}

func longForm() rpc.ToolRequestUserInputParams {
	var items []rpc.ToolRequestUserInputQuestion
	for i, header := range []string{"Release", "Platform", "Version", "Notes"} {
		items = append(items, rpc.ToolRequestUserInputQuestion{
			ID: fmt.Sprintf("q%d", i+1), Header: header, Input: "textarea", Default: &rpc.QuestionDefault{},
			Question: "What should the release plan say about " + strings.ToLower(header) + "?",
		})
	}
	var checks strings.Builder
	for i := range 38 {
		fmt.Fprintf(&checks, "Build %02d: verify release notes and install steps.\n", i+1)
	}
	items[3].Context = checks.String()
	return prompt(items...)
}

func scrollToEnd(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	activate(t, r, "Next")
	askHeading(t, r, "Platform", "2 of 4 · 5:00")
	unanswered(t, r)
	for i, name := range []string{"Version", "Notes"} {
		activate(t, r, "Skip")
		askHeading(t, r, name, fmt.Sprintf("%d of 4 · 5:00", i+3))
		unanswered(t, r)
	}
	before := r.Access.Find(t, "Review", platform.RoleButton)
	require(t, r.Key(key.NameEnd, 0))
	last := r.Access.Find(t, "Long text for Notes", platform.RoleTextField)
	if last.Bounds.Empty() || last.Disabled || r.Access.Find(t, "Review", platform.RoleButton).Bounds != before.Bounds {
		t.Fatalf("End did not expose Notes with a fixed footer: %+v", last)
	}
	r.Access.Request(t, last, platform.ActionFocus)
	require(t, r.Until("Notes focus", func() bool { return r.Access.Tree.Snapshot().Focus() == last.ID }))
	unanswered(t, r)
}

func activate(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	r.Access.Request(t, r.Access.Find(t, name, platform.RoleButton), platform.ActionActivate)
	require(t, r.Advance(0))
}

func askHeading(t *testing.T, r *guitest.Rig, title, status string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, title, platform.RoleHeading)
	want := "Question required · on Local. " + status + " left. Recommendations apply at timeout."
	if n.Description != want || n.Bounds.Empty() {
		t.Fatalf("wrong question heading for %q: %+v, want %q", title, n, want)
	}
	return n
}
