//go:build gui

package transcript

import (
	"strings"
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

func TestServerFieldsExposeOverridesWithoutBreakingJoiners(t *testing.T) {
	tail := strings.Repeat("x", 10000)
	source := "start\u202eא\u200dב" + tail
	for _, tc := range []struct{ kind, field, want, input string }{
		{rpc.KindAgent, "text", "start<U+202E>א\u200dב", source},
		{rpc.KindCommand, "command", "$ start<U+202E>א<U+200D>ב", source},
		{rpc.KindAgent, "text", "start<U+202E>א\u200dב", "start&#x202e;א\u200dב" + tail},
	} {
		t.Run(tc.field, func(t *testing.T) {
			withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
				return []rpc.HistoryTurn{frozenTurn("turn", rpc.StatusCompleted, d.header("item", tc.kind, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: tc.field, data: tc.input}))}
			}, func(t *testing.T, h *harness) {
				assertServerField(t, h, tc.want)
			})
		})
	}
	for name, format := range map[string]document.Format{
		"code": document.FormatCode, "notice": document.FormatNotice, "patch": document.FormatPatch,
	} {
		t.Run(name, func(t *testing.T) {
			assertLiteralField(t, format, source, tail)
		})
	}
}

func assertLiteralField(t *testing.T, format document.Format, source, tail string) {
	t.Helper()
	id := document.Identity{Endpoint: "local", Thread: "t", Turn: "u", Item: "i"}
	doc, err := document.New(document.Header{Identity: id, Format: format, Open: true}, source+"\nnext")
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err = doc.Append(" line")
	if err != nil {
		t.Fatal(err)
	}
	block := doc.Block(0)
	if got := block.Projection.Text; got != "start<U+202E>א\u200dב"+tail+"\nnext line" {
		t.Fatalf("literal display %.36q", got)
	}
	row := block.Rows[len(block.Rows)-1]
	if got := block.Projection.Text[row.Start:row.End]; got != "next line" {
		t.Fatalf("last row %q", got)
	}
	assertLiteralCopies(t, doc, source+"\nnext line")
}

func assertLiteralCopies(t *testing.T, doc *document.Document, source string) {
	t.Helper()
	var copied strings.Builder
	if err := doc.WriteSource(0, &copied); err != nil {
		t.Fatal(err)
	}
	if copied.String() != source {
		t.Fatalf("source copy %.36q", copied.String())
	}
	start, err := doc.Start()
	if err != nil {
		t.Fatal(err)
	}
	end, err := doc.End()
	if err != nil {
		t.Fatal(err)
	}
	if got, copyErr := doc.Text(start, end); copyErr != nil || got != source {
		t.Fatalf("selection copy %.36q: %v", got, copyErr)
	}
}

func assertServerField(t *testing.T, h *harness, want string) {
	t.Helper()
	found := false
	for _, n := range h.nodes {
		if strings.ContainsRune(n.Desc.Label, '\u202e') {
			t.Fatalf("raw override in %.36q", n.Desc.Label)
		}
		found = found || n.Desc.Class != semantic.Button && strings.HasPrefix(n.Desc.Label, want)
	}
	if !found {
		t.Fatalf("missing projected row starting with %q among %.160q", want, strings.Join(h.labels(), "|"))
	}
}
