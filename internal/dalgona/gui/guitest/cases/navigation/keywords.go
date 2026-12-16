//go:build gui

package navigation

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const prompt = "é verify"

var (
	messageKey = state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
	match      = rpc.KeywordMatch{Word: "verify", ByteRange: rpc.ByteRange{Start: 3, End: 9}, Hue: [2]int{30, 50}, Summary: "Check results"}
)

func matchKeywords(f *guitest.Fixture) error {
	f.Turns = nil
	f.Handlers["dalgona/keywords/match"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req struct {
			ThreadID string `json:"threadId"`
			Text     string `json:"text"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ThreadID != guitest.ThreadID {
			return nil, fmt.Errorf("keyword preview for wrong thread %q", req.ThreadID)
		}
		switch req.Text {
		case prompt:
			return rpc.Marshal(rpc.KeywordsMatchResponse{Matches: []rpc.KeywordMatch{match}})
		case "compare":
			return rpc.Marshal(rpc.KeywordsMatchResponse{})
		default:
			return nil, fmt.Errorf("unexpected keyword query %q", req.Text)
		}
	}
	return nil
}

func keywordPanel(t *testing.T, r *guitest.Rig) {
	visible(t, r, "Keywords", platform.RoleDialog)
	if visible(t, r, "Preview match", platform.RoleButton).Disabled || !visible(t, r, "Insert prompt", platform.RoleButton).Disabled {
		t.Fatal("empty preview must allow matching but not insertion")
	}
}

func scrollPreview(t *testing.T, r *guitest.Rig) {
	t.Helper()
	footer := visible(t, r, "Preview match", platform.RoleButton)
	at := f32.Pt(float32(r.Size.X)/2, float32(footer.Bounds.Min.Y)-24)
	require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, float32(r.Size.Y)*2)}))
	require(t, r.Advance(0))
}

func preview(t *testing.T, r *guitest.Rig, text, result string) {
	t.Helper()
	keywordPanel(t, r)
	scrollPreview(t, r)
	field := visible(t, r, "Preview prompt text", platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Advance(0))
	require(t, r.Input(key.EditEvent{Text: text}))
	if r.Access.Find(t, field.Name, field.Role).Value != text || r.Access.Find(t, "Insert prompt", platform.RoleButton).Disabled {
		t.Fatal("preview did not accept the supplied prompt")
	}
	require(t, r.Key(key.NameReturn, 0))
	require(t, r.Wait(result))
	scrollPreview(t, r)
	require(t, r.Wait(result))
}

func previewHit(t *testing.T, r *guitest.Rig) {
	preview(t, r, prompt, "Matched keywords (1)")
	require(t, r.Wait("verify · Check results"))
}

func previewMiss(t *testing.T, r *guitest.Rig) {
	preview(t, r, "compare", "No keywords matched this prompt.")
}

func matchedDraft(t *testing.T, r *guitest.Rig) {
	if draft := r.View.Draft(messageKey); draft.Text != prompt {
		t.Fatalf("wrong draft: %q", draft.Text)
	}
	hidden := hiddenDock(t, r)
	if hidden {
		if r.HasLabel("Keywords: verify") {
			t.Fatal("hidden dock showed a draft keyword line before matching")
		}
		r.Owner.Submit(state.MatchKeywords{Key: messageKey, Text: prompt})
	} else {
		require(t, r.Advance(time.Second))
		if visible(t, r, "Message", platform.RoleTextField).Value != prompt {
			t.Fatal("composer lost the keyword draft")
		}
	}
	require(t, r.Until("keyword result for the draft", func() bool {
		return matchesPrompt(r.View.DraftKeywords(messageKey))
	}))
	if hidden && r.HasLabel("Keywords: verify") {
		t.Fatal("matched result escaped the clipped composer")
	}
	if r.Size.X > 320 && !r.HasLabel("Keywords: verify") {
		t.Fatal("matched draft did not list verify")
	}
}

func matchesPrompt(kw state.DraftKeywords) bool {
	return kw.Text == prompt && slices.Equal(kw.Matches, []rpc.KeywordMatch{match})
}

func markedMessage(f *guitest.Fixture) error {
	return message(f, match)
}

func invalidMessage(f *guitest.Fixture) error {
	invalid := match
	invalid.ByteRange.Start = 1
	return message(f, invalid)
}

func message(f *guitest.Fixture, mark rpc.KeywordMatch) error {
	raw, err := rpc.Marshal(mark)
	if err != nil {
		return err
	}
	item, err := f.Item("prompt", rpc.KindUser, map[string]any{"keywords": []jsontext.Value{raw}}, guitest.Field{Name: "text", Data: prompt})
	if err != nil {
		return err
	}
	f.Turns = []rpc.HistoryTurn{{
		TurnID: "turn-1", TurnRevision: "prompt-v1", Status: rpc.StatusCompleted,
		Items: []rpc.ItemHeader{item}, ItemsComplete: true, NextItemIndex: 1,
	}}
	return nil
}

func promptNode(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	var node platform.SemanticNode
	require(t, r.Until("original UTF-8 user message", func() bool {
		for _, n := range r.Access.Nodes {
			if n.TextGroup != "" && n.Role == platform.RoleDocument && n.Value == prompt {
				node = n
				return true
			}
		}
		return false
	}))
	return node
}

func highlighted(t *testing.T, r *guitest.Rig) {
	n := promptNode(t, r)
	if n.Bounds.Empty() || n.Selection != (textinput.Range{}) {
		t.Fatalf("expected an unselected prompt in the transcript: %+v", n)
	}
	require(t, r.Wait("Keywords: verify"))
}

func selectedKeyword(t *testing.T, r *guitest.Rig) {
	n := promptNode(t, r)
	require(t, r.Wait("Keywords: verify"))
	selection := textinput.Range{Start: 3, End: len(prompt)}
	require(t, r.Access.Tree.Request(platform.AccessibilityIntent{
		Node: n.ID, Revision: r.Access.Tree.Snapshot().Revision(), Action: platform.ActionSelectText, Selection: selection,
	}))
	after := promptNode(t, r)
	if after.Bounds.Empty() || after.Selection != selection || after.ID != n.ID || !r.HasLabel("Keywords: verify") {
		t.Fatalf("keyword selection changed the range or lost its marks: %+v", after)
	}
}

func invalidRange(t *testing.T, r *guitest.Rig) {
	n := promptNode(t, r)
	if n.Bounds.Empty() || r.HasLabel("Keywords: verify") {
		t.Fatal("a range splitting é obscured the prompt or produced a mark")
	}
}
