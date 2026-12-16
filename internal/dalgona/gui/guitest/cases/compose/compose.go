//go:build gui

package compose

import (
	"image"
	"slices"
	"testing"
	"unicode/utf8"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

var (
	thread = state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}
	draft  = state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
)

const (
	prompt = "Check the header contrast."
	typed  = "Compare the palettes"
)

func conversation(f *guitest.Fixture) error {
	user, err := f.Item("prompt", rpc.KindUser, nil, guitest.Field{Name: "text", Data: prompt})
	if err != nil {
		return err
	}
	f.Turns = []rpc.HistoryTurn{{
		TurnID: "turn-1", TurnRevision: "rev-1", Status: rpc.StatusCompleted,
		StartedAt: guitest.BaseUnix - 15, CompletedAt: guitest.BaseUnix - 10, DurationMs: 5000,
		Items: []rpc.ItemHeader{user}, ItemsComplete: true, NextItemIndex: 1,
	}}
	return nil
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func dockBounds(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	for _, n := range r.Nodes {
		if n.Desc.Label == "Composer dock" {
			return n.Desc.Bounds
		}
	}
	t.Fatal("window did not lay out the composer dock")
	return image.Rectangle{}
}

func collapsed(t *testing.T, r *guitest.Rig) bool {
	t.Helper()
	dock := dockBounds(t, r)
	if !dock.Empty() {
		return false
	}
	if dock != image.Rect(0, r.Size.Y, r.Size.X, r.Size.Y) || r.Metric.PxPerSp <= r.Metric.PxPerDp {
		t.Fatalf("unexpected composer collapse: %v", dock)
	}
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleTextField && n.Name == "Message" {
			t.Fatalf("zero-height dock exposed an editor: %+v", n)
		}
	}
	return true
}

func inputBeforeTextResize(exercise func(*testing.T, *guitest.Rig)) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		ready(t, r)
		if !collapsed(t, r) {
			exercise(t, r)
			return
		}
		scale := r.Metric.PxPerSp
		r.Metric.PxPerSp = r.Metric.PxPerDp
		check(t, r.Advance(0))
		exercise(t, r)
		before := r.View.Draft(draft)
		queue := r.View.FollowUps(draft)
		r.Metric.PxPerSp = scale
		check(t, r.Until("retained composer state after text scaling", func() bool {
			after := r.View.Draft(draft)
			return before.Text == after.Text && slices.Equal(before.Attachments, after.Attachments) &&
				slices.EqualFunc(queue, r.View.FollowUps(draft), func(a, b state.FollowUp) bool { return a.ID == b.ID && a.Text == b.Text })
		}))
		if !collapsed(t, r) {
			r.Access.Find(t, "Message", platform.RoleTextField)
		}
	}
}

func ready(t *testing.T, r *guitest.Rig) {
	t.Helper()
	item := r.Fixture.Turns[0].Items[0]
	reads := []state.ReadContent{{Thread: thread, Item: state.ItemKey{Turn: "turn-1", Item: item.ID}, ContentID: item.Contents[0].ContentID}}
	check(t, r.UntilContent("composer history, model, and settings", reads, func() bool {
		ep := r.View.Endpoints()[0]
		_, known := r.View.AcceptsImages(thread)
		return known && ep.Approval == "ask" && ep.Config.ModelReasoningEffort == "high" && slices.Equal(r.View.Prompts(thread), []string{prompt})
	}))
}

func focus(t *testing.T, r *guitest.Rig) {
	t.Helper()
	r.Router.Source().Execute(key.FocusCmd{Tag: r.Composer.FocusTag()})
	check(t, r.Advance(0))
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if field.ID != r.Access.Tree.Snapshot().Focus() || field.Placeholder != "Message the agent…" {
		t.Fatalf("expected focused message editor, got %+v", field)
	}
}

func enterText(t *testing.T, r *guitest.Rig, text string) {
	t.Helper()
	end := utf8.RuneCountInString(text)
	check(t, r.Input(key.EditEvent{Text: text}, key.SelectionEvent{Start: end, End: end}))
	check(t, r.Until("committed draft "+text, func() bool { return r.View.Draft(draft).Text == text }))
	editor(t, r, text, textinput.Range{Start: len(text), End: len(text)})
}

func button(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	if n.Disabled {
		t.Fatalf("disabled composer action %q: %s", name, n.Reason)
	}
	gio, ok := r.Button(name)
	if !ok || gio.Desc.Bounds.Empty() || gio.Desc.Bounds.Intersect(dockBounds(t, r)).Empty() != n.Bounds.Empty() {
		t.Fatalf("action %q has inconsistent dock bounds: Gio %v, accessibility %v", name, gio.Desc.Bounds, n.Bounds)
	}
	return n
}

func editor(t *testing.T, r *guitest.Rig, text string, selection textinput.Range) {
	t.Helper()
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if field.Value != text || field.Selection != selection {
		t.Fatalf("message %q selected %+v, want %q selected %+v", field.Value, field.Selection, text, selection)
	}
}

func firstPaint(want string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		ready(t, r)
		if d := r.View.Draft(draft); d.Text != want || len(d.Attachments) != 0 {
			t.Fatalf("unexpected initial draft: %+v", d)
		}
		if !collapsed(t, r) {
			editor(t, r, want, textinput.Range{Start: len(want), End: len(want)})
			button(t, r, "Send")
			field := r.Access.Find(t, "Message", platform.RoleTextField)
			if field.Placeholder != "Message the agent…" || field.Bounds.Empty() {
				t.Fatalf("first-paint message field: %+v", field)
			}
		}
	}
}

func typeDraft(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, typed)
	button(t, r, "Send")
}

func rejectedEdit(t *testing.T, r *guitest.Rig) {
	typeDraft(t, r)
	check(t, r.Input(key.EditEvent{Range: key.Range{Start: len(typed), End: len(typed)}, Text: "bad\x00edit"}))
	check(t, r.Advance(0))
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	notice := r.Access.Find(t, "The text contains a NUL character, which a message cannot carry; remove it.", platform.RoleError)
	if notice.Target != field.ID || field.Value != typed || r.View.Draft(draft).Text != typed {
		t.Fatalf("rejected edit corrupted the draft or lost its error: %+v", field)
	}
	button(t, r, "Copy rejected text")
}

func selectDraft(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, "Check 색상 now")
	check(t, r.Input(key.SelectionEvent{Start: 6, End: 8}))
	editor(t, r, "Check 색상 now", textinput.Range{Start: 6, End: 12})
}

func preedit(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, "Check ")
	check(t, r.Input(
		key.EditEvent{Range: key.Range{Start: 6, End: 6}, Text: "한"},
		key.CompositionEvent{Start: 6, End: 7}, key.SelectionEvent{Start: 7, End: 7},
		key.SnippetEvent{Start: 0, End: 7},
	))
	check(t, r.Key(key.NameReturn, 0))
	ime := r.Router.EditorState()
	if ime.Snippet.Text != "Check 한" || ime.Selection.CompositionBounds.Empty() || r.View.Draft(draft).Text != "Check " || len(r.View.Mutations()) != 0 {
		t.Fatalf("preedit entered the draft or lost its range: IME %+v, draft %+v", ime, r.View.Draft(draft))
	}
}

func recall(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, typed)
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionSelectText)
	check(t, r.Advance(0))
	editor(t, r, typed, textinput.Range{})
	if got := r.View.Prompts(thread); !slices.Equal(got, []string{prompt}) {
		t.Fatalf("history before recall = %q, want %q", got, prompt)
	}
	check(t, r.Key(key.NameUpArrow, 0))
	editor(t, r, prompt, textinput.Range{})
	if got := r.View.Draft(draft).Text; got != typed {
		t.Fatalf("recall overwrote saved draft with %q", got)
	}
}

func historySearch(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	check(t, r.Key("R", key.ModCtrl))
	check(t, r.Input(key.EditEvent{Text: "header"}, key.SelectionEvent{Start: 6, End: 6}))
	search := r.Access.Find(t, "Search prompt history", platform.RoleTextField)
	if search.ID != r.Access.Tree.Snapshot().Focus() || search.Value != "header" || r.View.Draft(draft).Text != "" {
		t.Fatalf("reverse search did not own the query: %+v", search)
	}
}

func slash(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, "/")
	choice(t, r, "/model")
}

func slashFocus(t *testing.T, r *guitest.Rig) {
	slash(t, r)
	check(t, r.Key(key.NameDownArrow, 0))
	choice(t, r, "/settings")
}

func slashCancel(t *testing.T, r *guitest.Rig) {
	slash(t, r)
	check(t, r.Key(key.NameEscape, 0))
	if _, ok := r.Button("/model"); ok || r.View.Draft(draft).Text != "/" {
		t.Fatal("Escape must dismiss command suggestions without losing the slash")
	}
	editor(t, r, "/", textinput.Range{Start: 1, End: 1})
}

func choice(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	option, ok := r.Button(name)
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if !ok || !option.Desc.Selected || option.Desc.Bounds.Empty() || n.Disabled || !n.Selected || !n.Selectable ||
		option.Desc.Bounds.Max.Y > field.Bounds.Min.Y || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("expected selected suggestion %q, got %+v", name, n)
	}
}
