//go:build gui

package composer

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func countPutDraftText(intents []state.Intent, want string) int {
	puts := 0
	for _, intent := range intents {
		if put, ok := intent.(state.PutDraft); ok && put.Draft.Text == want {
			puts++
		}
	}
	return puts
}

func TestInsertQuoteAppliesAfterBindAdoptPushesDraftAndWakes(t *testing.T) {
	h := newHarness(t, Host{})
	envWakes := 0
	h.env.Wake = func() { envWakes++ }
	h.view.openThread("")
	h.view.drafts[testKey] = state.Draft{Text: "Please review this:", Revision: 1}

	h.dock.InsertQuote("`surface.go`\n```diff\n+return border\n```")
	select {
	case <-h.woke:
	default:
		t.Fatal("InsertQuote did not call host.Wake")
	}

	h.frame()
	want := "Please review this:\n\n`surface.go`\n```diff\n+return border\n```\n"
	if got := h.dock.editor.Draft().Text; got != want {
		t.Fatalf("composer text = %q, want %q", got, want)
	}
	if envWakes != 1 {
		t.Fatalf("env.Wake called %d times, want 1", envWakes)
	}
	if puts := countPutDraftText(h.intents, want); puts != 1 {
		t.Fatalf("PutDraft with quoted text count = %d, want 1 (intents=%+v)", puts, h.intents)
	}

	h.dock.InsertQuote("```diff\n-old\n```")
	h.frame()
	if !strings.HasSuffix(h.dock.editor.Draft().Text, "```diff\n-old\n```\n") {
		t.Fatalf("second quote not appended: %q", h.dock.editor.Draft().Text)
	}
}
