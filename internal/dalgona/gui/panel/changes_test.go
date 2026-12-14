//go:build gui

package panel

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const samplePatchA = "--- a/internal/gui/surface.go\n" +
	"+++ b/internal/gui/surface.go\n" +
	"@@ -10,3 +10,4 @@\n" +
	" func alpha() int {\n" +
	"-\treturn 0\n" +
	"+\tif ready {\n" +
	"+\t\treturn 1\n" +
	" }\n"

const samplePatchB = "--- a/cmd/dalgona/main.go\n" +
	"+++ b/cmd/dalgona/main.go\n" +
	"@@ -1,2 +1,3 @@\n" +
	" package main\n" +
	"+// added\n" +
	" func main() {}\n"

func TestChangesPanelEmptyState(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(440, 800)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want(changesEmptyText)
}

func TestChangesPanelAggregatesFiltersCyclesSplitsAndQuotes(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{
			ID: "turn-1",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "turn-1", Item: "item-1"},
					Header: rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1},
					},
				},
			},
		},
		{
			ID: "turn-2",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "turn-2", Item: "item-2"},
					Header: rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "cmd/dalgona/main.go", Kind: rpc.KindAdd, Diff: samplePatchB, Additions: 1, Deletions: 0},
					},
				},
			},
		},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("1/2", "internal/gui/surface.go", "cmd/dalgona/main.go", "if ready")

	h.click("Next")
	h.want("2/2", "package main")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")
	h.press(key.NameRightArrow, 0)
	h.want("2/2")

	h.click("Split")
	if !h.changes.panel.split {
		t.Fatal("clicking Split did not enable split diff mode")
	}
	h.click("Unified")
	if h.changes.panel.split {
		t.Fatal("clicking Unified did not return to unified diff mode")
	}

	h.click("Quote")
	if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], "cmd/dalgona/main.go") || !strings.Contains(h.quotes[0], "```diff") {
		t.Fatalf("Quote emitted %+v, want fenced diff for cmd/dalgona/main.go", h.quotes)
	}

	ed := h.changes.panel.ensureFilter()
	h.focus(ed.Tag())
	if !h.changes.TextInputFocused(h.gtx(new(op.Ops))) {
		t.Fatal("TextInputFocused returned false while Changes filter editor held focus")
	}
	if err := ed.SetDraft(textinput.Draft{Text: "surface"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("1/1", "internal/gui/surface.go")
	h.reject("cmd/dalgona/main.go")
	if err := ed.SetDraft(textinput.Draft{Text: "absent"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("Clear the filter")
}

func assertDecodedWireChange(t *testing.T, raw string, wantKind string, wantAdds, wantDels int) {
	t.Helper()
	entries, err := decodeWireChanges([]byte(raw))
	if err != nil {
		t.Fatalf("decodeWireChanges error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("decodeWireChanges len = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.kind != wantKind || got.additions != wantAdds || got.deletions != wantDels {
		t.Fatalf("decoded = (%s +%d -%d), want (%s +%d -%d)", got.kind, got.additions, got.deletions, wantKind, wantAdds, wantDels)
	}
}

func TestChangesPanelDecodesPagedWireFormatsAndRequestsMissingPages(t *testing.T) {
	assertDecodedWireChange(t, `[{"path":"a.go","kind":{"type":"update"},"additions":3,"deletions":1,"diff":"@@ -1,1 +1,1 @@\n-old\n+new\n"}]`, rpc.KindUpdate, 3, 1)
	assertDecodedWireChange(t, `[{"path":"b.go","kind":"add","diff":"@@ -0,0 +1,2 @@\n+one\n+two\n"}]`, rpc.KindAdd, 2, 0)

	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(440, 800)
	h.thread = threadA
	tv := idleThread(threadA, "Paged work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key: state.ItemKey{Turn: "turn-1", Item: "item-f1"},
			Header: rpc.ItemHeader{
				ID:   "item-f1",
				Type: rpc.KindFileChange,
				Contents: []rpc.ContentReference{{
					ContentID: "item-f1.changes.0",
					Field:     "changes",
					Encoding:  "json",
				}},
			},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	reads := submitted[state.ReadContent](h.take())
	if len(reads) != 1 || reads[0].ContentID != "item-f1.changes.0" || reads[0].Offset != 0 {
		t.Fatalf("paged ReadContent intents = %+v, want one read at offset 0", reads)
	}
}

func TestStandaloneChangesSurvivesModalPanelsOpenAndClose(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(900, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1}},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("internal/gui/surface.go")

	modalClosed := 0
	h.panels.Opened(shell.Route{Panel: "settings", Thread: threadA})
	renderConcurrent := func() {
		h.now = h.now.Add(16 * time.Millisecond)
		ops := new(op.Ops)
		gtx := h.gtx(ops)
		dockEnv := h.env()
		dockEnv.Docked, dockEnv.Modal = true, true
		h.changes.Layout(gtx, dockEnv)
		modalEnv := h.env()
		modalEnv.Docked, modalEnv.Modal = false, true
		modalEnv.Close = func() { modalClosed++ }
		h.panels.Layout(gtx, modalEnv)
		h.router.Frame(ops)
		h.nodes = h.router.AppendSemantics(nil)
	}
	renderConcurrent()
	renderConcurrent()
	h.want("internal/gui/surface.go", "Settings")

	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderConcurrent()
	if modalClosed != 1 {
		t.Fatalf("modal Settings closed %d times, want 1", modalClosed)
	}
	if h.closed != 0 {
		t.Fatalf("docked Changes closed %d times while closing modal Settings, want 0", h.closed)
	}
	h.settle()
	h.want("internal/gui/surface.go", "if ready")
}

func TestDockedChangesArrowsRequireFocusInsideDrawer(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key:    state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header: rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{
				{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1},
				{Path: "cmd/dalgona/main.go", Kind: rpc.KindAdd, Diff: samplePatchB, Additions: 1, Deletions: 0},
			},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("1/2")

	h.focus(&h.outside)
	h.press(key.NameRightArrow, 0)
	h.want("1/2")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")

	h.focus(&h.changes.panel.nextBtn.Clickable)
	h.press(key.NameRightArrow, 0)
	h.want("2/2")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")

	h.focus(&h.outside)
	h.press(key.NameRightArrow, 0)
	h.want("1/2")
}

func TestFormatChangesASTHeaderPluralization(t *testing.T) {
	tests := []struct {
		name string
		sum  *rpc.ASTDiffSummary
		want string
	}{
		{
			name: "singular import edit and singular call",
			sum: &rpc.ASTDiffSummary{
				Language:     "go",
				Symbols:      []rpc.ASTSymbolDelta{{Name: "Parse", Change: "signature"}},
				ImportsAdded: []string{"context"},
				CallsChanged: []string{"Parse"},
			},
			want: "AST · go · signature changed Parse · 1 import edit · 1 call",
		},
		{
			name: "singular removed import only",
			sum: &rpc.ASTDiffSummary{
				Language:       "go",
				ImportsRemoved: []string{"fmt"},
			},
			want: "AST · go · 1 import edit",
		},
		{
			name: "plural import edits and plural calls with overflow symbols",
			sum: &rpc.ASTDiffSummary{
				Language: "ts",
				Symbols: []rpc.ASTSymbolDelta{
					{Name: "A", Change: "added"},
					{Name: "B", Change: "removed"},
					{Name: "C", Change: "signature"},
					{Name: "D", Change: "body"},
				},
				ImportsAdded:   []string{"a"},
				ImportsRemoved: []string{"b"},
				CallsChanged:   []string{"A", "B", "C"},
			},
			want: "AST · ts · added A, removed B, signature changed C +1 more · 2 import edits · 3 calls",
		},
		{
			name: "zero imports and calls omitted",
			sum:  &rpc.ASTDiffSummary{Language: "go"},
			want: "AST · go",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatChangesASTHeader(tc.sum); got != tc.want {
				t.Fatalf("formatChangesASTHeader() = %q, want %q", got, tc.want)
			}
		})
	}
}
