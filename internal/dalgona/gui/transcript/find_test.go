//go:build gui

package transcript

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func findText() string {
	var s strings.Builder
	s.WriteString("First needle here\n\n```go\n")
	for i := 1; i <= 12; i++ {
		line := "code " + strconv.Itoa(i)
		if i == 9 {
			line = "needle in code"
		}
		s.WriteString(line + "\n")
	}
	s.WriteString("```\n\nLast needle")
	return s.String()
}

func (h *harness) findQuery(query string) {
	h.t.Helper()
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 1 << 20}, Text: query})
	h.frame()
}

func (h *harness) selectedText() string {
	h.t.Helper()
	p := h.tr.panes[h.key]
	if !p.sel.Selected {
		return ""
	}
	text, err := p.scope.Copy(context.Background(), p.sel.Selection, residentPager{})
	if err != nil {
		h.t.Fatal(err)
	}
	return text
}

func (h *harness) expectMatch(status string, block int) {
	h.t.Helper()
	h.expect(status)
	if got := h.selectedText(); got != "needle" {
		h.t.Fatalf("%s selected %q, want the match", status, got)
	}
	if got := h.focusBlock(); got != block {
		h.t.Fatalf("%s put the match in block %d, want %d", status, got, block)
	}
	if n := len(h.announced); n == 0 || h.announced[n-1].Text != status {
		h.t.Fatalf("announcements %+v, want %q last", h.announced, status)
	}
}

func openTranscriptFind(t *testing.T, h *harness) {
	t.Helper()
	h.tap(h.textPoint("First"), 0)
	h.keyPress("F", key.ModShortcut)
	h.frame()
	h.expect("Close find")
	if !h.tr.find.open || !h.router.Source().Focused(h.tr.find.field.Tag()) {
		t.Fatal("Ctrl+F did not open the find field with keyboard focus")
	}
}

func pressFindBar(t *testing.T, h *harness) {
	t.Helper()
	before := h.tr.panes[h.key].sel.Selection
	bar, _ := h.button("Close find")
	h.tap(f32.Pt(float32(bar.Desc.Bounds.Min.X-40), float32(bar.Desc.Bounds.Max.Y+6)), 0)
	h.frame()
	if got := h.tr.panes[h.key].sel.Selection; got != before || !h.router.Source().Focused(h.tr.find.field.Tag()) {
		t.Fatal("a press on the find bar reached the transcript under it or left the find field")
	}
}

func codeFold(t *testing.T, p *pane) document.Fold {
	t.Helper()
	for _, r := range p.order {
		for _, f := range r.doc.Folds() {
			if f.Kind == document.FoldCode {
				return f
			}
		}
	}
	t.Fatal("the transcript has no foldable code block")
	return document.Fold{}
}

func TestFindSearchesTheThreadTranscriptAndRevealsEachMatch(t *testing.T) {
	withTranscript(t, assistantTurn(findText()), func(t *testing.T, h *harness) {
		h.frame()
		p := h.tr.panes[h.key]
		h.click("Collapse code")
		h.settle()
		if fold := codeFold(t, p); !p.scope.Folded(fold.Key) {
			t.Fatal("test needs the code block folded")
		}
		openTranscriptFind(t, h)
		steps := []struct {
			status string
			block  int
		}{
			{"Match 1 of 3 in 1 transcript item.", 0},
			{"Match 2 of 3 in 1 transcript item.", 1},
			{"Match 3 of 3 in 1 transcript item.", 2},
			{"Match 1 of 3 in 1 transcript item.", 0},
		}
		h.findQuery("needle")
		h.expect("1/3")
		for i, want := range steps {
			if i > 0 {
				h.keyPress(key.NameReturn, 0)
				h.frame()
			}
			h.expectMatch(want.status, want.block)
		}
		checkFindPrevNextAndShortcuts(t, h)
		if fold := codeFold(t, p); p.scope.Folded(fold.Key) || h.tr.review.active() {
			t.Fatal("the match inside the folded code block left the block folded, or Find opened Full text")
		}
		pressFindBar(t, h)
		h.findQuery("absent")
		h.expect("No matches in 1 transcript item.", "0/0")
		h.keyPress(key.NameEscape, 0)
		h.frame()
		if h.has("Close find") || !h.router.Source().Focused(&h.tr.focus) {
			t.Fatal("Escape left the find bar open or did not return focus to the transcript")
		}
	})
}

func checkFindPrevNextAndShortcuts(t *testing.T, h *harness) {
	t.Helper()
	h.keyPress(key.NameReturn, key.ModShift)
	h.frame()
	h.expect("3/3")
	h.expectMatch("Match 3 of 3 in 1 transcript item.", 2)
	h.keyPress("G", key.ModShortcut|key.ModShift)
	h.frame()
	h.expect("2/3")
	h.expectMatch("Match 2 of 3 in 1 transcript item.", 1)
	h.keyPress("G", key.ModShortcut)
	h.frame()
	h.expect("3/3")
	h.expectMatch("Match 3 of 3 in 1 transcript item.", 2)
	h.click("Previous match")
	h.expect("2/3")
	h.expectMatch("Match 2 of 3 in 1 transcript item.", 1)
	h.click("Next match")
	h.expect("3/3")
	h.expectMatch("Match 3 of 3 in 1 transcript item.", 2)
}

func TestFindNamesTheItemsThatAreOnlyPartlyLoaded(t *testing.T) {
	withTranscript(t, spilled, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 9600 lines.")
		h.tap(f32.Pt(10, 40), 0)
		h.keyPress("F", key.ModShortcut)
		h.frame()
		h.findQuery("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde")
		h.expect("Match 1 of 10 in 1 transcript item. 1 item is only partly loaded here; open Full text to search all of its text.")
	})
}

func TestShellFindOpenerAndFindRequestedKeepFocusOnFindEditorAcrossFrames(t *testing.T) {
	withTranscript(t, assistantTurn("First needle here\n\nSecond needle"), func(t *testing.T, h *harness) {
		var opener shell.FindOpener = h.tr
		opener.OpenFind()
		pending := h.tr.FocusTag()
		h.findRequested = true
		h.frame()
		h.findRequested = false
		h.router.Source().Execute(key.FocusCmd{Tag: pending})
		h.frame()
		if !h.tr.find.open || !h.router.Source().Focused(h.tr.find.field.Tag()) {
			t.Fatal("shell FindOpener + next-frame FocusTag did not keep focus on Find editor")
		}
		h.keyPress(key.NameEscape, 0)
		h.frame()
		if h.tr.find.open || h.tr.FocusTag() != &h.tr.focus {
			t.Fatal("closing Find did not restore Transcript.FocusTag to transcript focus")
		}
		h.findRequested = true
		h.frame()
		h.findRequested = false
		h.frame()
		if !h.tr.find.open || !h.router.Source().Focused(h.tr.find.field.Tag()) {
			t.Fatal("env.FindRequested did not open and focus Find editor")
		}
	})
}
