package scripthost_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func scriptCompletions(events []event.Seqd) []event.ScriptCompleted {
	var out []event.ScriptCompleted
	for _, item := range events {
		if value, ok := item.Event.(event.ScriptCompleted); ok {
			out = append(out, value)
		}
	}
	return out
}

func TestLongScriptErrorIsCutToTheJournalBound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(evalCall("fail(\"é\" * 40000)"), text("done"))
	events := h.idle(h.run("run the cell"))
	completed := scriptCompletions(events)
	if len(completed) != 1 || completed[0].OK {
		t.Fatalf("script.completed = %+v, want one failure", completed)
	}
	got := completed[0].Error
	if len(got) > event.MaxInlineBytes || !utf8.ValidString(got) || !strings.HasSuffix(got, "[truncated]") || !strings.Contains(got, "éé") {
		t.Fatalf("journaled error = %d bytes, valid %v; want a cut UTF-8 error of at most %d bytes", len(got), utf8.ValidString(got), event.MaxInlineBytes)
	}
	if done := outputs(events)["e"]; done.OK || !strings.Contains(done.Output, `"status":"failed"`) {
		t.Fatalf("eval output = %.200s", done.Output)
	}
}
