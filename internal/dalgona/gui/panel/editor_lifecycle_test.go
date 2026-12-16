//go:build gui

package panel

import (
	"io"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func (h *harness) wantCommittedField(f *field, text string, selection textinput.Range) platform.SemanticNode {
	h.t.Helper()
	if h.closed+len(h.opened)+len(h.navigated) != 0 || len(h.intents) != 0 {
		h.t.Fatalf("editing %s closed %d, opened %v, navigated %v, submitted %v", f.label, h.closed, h.opened, h.navigated, h.intents)
	}
	n := h.ax.Find(h.t, f.label, platform.RoleTextField)
	if !h.focused(f.editor.Tag()) || h.ax.Tree.Snapshot().Focus() != n.ID {
		h.t.Fatalf("%s lost input or accessibility focus", f.label)
	}
	if got := f.text(); got != text || n.Value != text || n.Selection != selection {
		h.t.Fatalf("%s committed %q, accessible %q at %v; want %q at byte range %v", f.label, got, n.Value, n.Selection, text, selection)
	}
	return n
}

func TestSideQuestionCompositionCommitsOnceWithoutSubmitting(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.open(shell.Route{Panel: "btw", Thread: threadA})
	question := &h.panels.btw.question
	h.focus(question.editor.Tag())
	h.router.Queue(key.EditEvent{Text: "왜?"}, key.SelectionEvent{Start: 1, End: 1})
	h.frame()
	before := textinput.Range{Start: 3, End: 3}
	h.wantCommittedField(question, "왜?", before)

	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "ㅇ"},
		key.SnippetEvent{End: 3}, key.CompositionEvent{Start: 1, End: 2}, key.SelectionEvent{Start: 2, End: 2})
	h.frame()
	if got := h.router.EditorState().Snippet.Text; got != "왜ㅇ?" {
		t.Fatalf("IME surrounding text %q does not include the preedit", got)
	}
	h.wantCommittedField(question, "왜?", before)
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 2}, Text: "요"},
		key.CompositionEvent{Start: -1, End: -1}, key.SelectionEvent{Start: 2, End: 2})
	h.press(key.NameReturn, 0)
	h.wantCommittedField(question, "왜요?", textinput.Range{Start: 6, End: 6})
	h.press("Z", key.ModShortcut)
	h.wantCommittedField(question, "왜?", before)
	h.press(key.NameReturn, 0)
	if got := params[rpc.BtwAskParams](t, h.call(rpc.MethodBtwAsk)); got.Question != "왜?" {
		t.Fatalf("later Return sent %q instead of the restored question", got.Question)
	}
}

func TestResumeFilterCancelAndRejectionPreserveSelectionForPaste(t *testing.T) {
	h := resumeHarness(t)
	h.ax = accesstest.New()
	filter := &h.panels.resume.filter
	h.focus(filter.editor.Tag())
	h.take()
	h.router.Queue(key.EditEvent{Text: "box"}, key.SelectionEvent{Start: 1, End: 3})
	h.frame()
	selected := textinput.Range{Start: 1, End: 3}
	h.wantCommittedField(filter, "box", selected)
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 3}, Text: "하"},
		key.SnippetEvent{End: 2}, key.CompositionEvent{Start: 1, End: 2}, key.SelectionEvent{Start: 2, End: 2})
	h.frame()
	if got := h.router.EditorState().Snippet.Text; got != "b하" {
		t.Fatalf("IME surrounding text %q did not replace the selected suffix", got)
	}
	h.wantCommittedField(filter, "box", selected)
	if got := h.items(); !slices.Equal(got, []string{"Infra @ box", "Deploy @ box"}) {
		t.Fatalf("unfinished composition changed the filtered threads to %q", got)
	}
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 2}},
		key.CompositionEvent{Start: -1, End: -1}, key.SelectionEvent{Start: 1, End: 1})
	h.press(key.NameEscape, 0)
	h.wantCommittedField(filter, "box", selected)

	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 3}, Text: "한\n글"})
	h.frame()
	n := h.wantCommittedField(filter, "box", selected)
	if fault := h.ax.Find(t, n.Description, platform.RoleError); fault.Target != n.ID {
		t.Fatalf("rejected edit was reported against %q, want %q", fault.Target, n.ID)
	}
	h.router.Queue(key.Event{Name: "V", Modifiers: key.ModShortcut, State: key.Press})
	h.frame()
	if !h.router.ClipboardRequested() {
		t.Fatal("paste did not request a Gio transfer")
	}
	h.router.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser {
		return io.NopCloser(strings.NewReader("한글"))
	}})
	h.frame()
	h.wantCommittedField(filter, "b한글", textinput.Range{Start: 7, End: 7})
	h.press("Z", key.ModShortcut)
	h.wantCommittedField(filter, "box", selected)
}
