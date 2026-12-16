//go:build gui

package transcript

import (
	json "encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

const stressPlaced = 3*600/20 + 2

func stressCode(d *daemon) []rpc.HistoryTurn {
	var b strings.Builder
	b.WriteString("```go\n")
	for i := range 100_000 {
		fmt.Fprintf(&b, "line %06d\n", i)
	}
	b.WriteString("```\n")
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted, d.header("a", rpc.KindAgent, nil, fieldData{name: "text", data: b.String()}))}
}

func stressTable(d *daemon) []rpc.HistoryTurn {
	var b strings.Builder
	b.WriteString("| key | value |\n|---|---|\n")
	for i := range 20_000 {
		fmt.Fprintf(&b, "| k%05d | v%05d |\n", i, i)
	}
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted, d.header("a", rpc.KindAgent, nil, fieldData{name: "text", data: b.String()}))}
}

func stressDiff(d *daemon) []rpc.HistoryTurn {
	var b strings.Builder
	b.WriteString("@@ -1,49999 +1,49999 @@\n")
	for i := range 49_999 {
		fmt.Fprintf(&b, "-old %05d\n+new %05d\n", i, i)
	}
	changes, err := json.Marshal([]map[string]any{{"path": "big.txt", "kind": map[string]string{"type": "update"}, "diff": b.String(), "additions": 49_999, "deletions": 49_999}})
	if err != nil {
		d.t.Fatal(err)
	}
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted, d.header("f", rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: "changes", data: string(changes), json: true}))}
}

type stressCase struct {
	name        string
	rows        int
	first, last string
	turns       func(*daemon) []rpc.HistoryTurn
}

var stressCases = []stressCase{
	{name: "100,000-line code block", rows: 100_000, first: "line 000000", last: "line 099999", turns: stressCode},
	{name: "20,000-row table", rows: 20_001, first: "key\tvalue", last: "k19999\tv19999", turns: stressTable},
	{name: "100,000-line diff", rows: 100_000, first: "diff big.txt · Changed · +49999 −49999", last: "+new 49998", turns: stressDiff},
}

func TestStressDocumentsLayOutOneWindowAtTheEndMiddleAndTop(t *testing.T) {
	for _, c := range stressCases {
		t.Run(c.name, func(t *testing.T) {
			withTranscriptAt(t, "high", c.turns, func(t *testing.T, h *harness) { checkStressCase(t, h, c) })
		})
	}
}

func checkStressCase(t *testing.T, h *harness, c stressCase) {
	t.Helper()
	if r := h.tr.panes[h.key].rows[identity(h.key, "u1", "f")]; r != nil {
		h.click("Details")
		r.diffActions.full = true
	}
	h.settleUntil(c.last)
	p := h.tr.panes[h.key]
	if p.vp.Rows() != c.rows || !p.vp.Following() {
		t.Fatalf("%d rows, following %v, want %d rows at the end", p.vp.Rows(), p.vp.Following(), c.rows)
	}
	checkStressFrame(t, h, p)
	h.scroll(-50_000)
	h.frame()
	checkStressFrame(t, h, p)
	if at := p.vp.RowAt(p.vp.Offset()); p.vp.Following() || at == 0 || at >= c.rows-30 {
		t.Fatalf("scrolling 50,000 dp up rests at row %d, following %v", at, p.vp.Following())
	}
	h.scroll(float32(-p.vp.Total()))
	h.settleUntil(c.first)
	if p.vp.Offset() != 0 {
		t.Fatalf("the top of the document rests at offset %v", p.vp.Offset())
	}
	checkStressFrame(t, h, p)
}

func checkStressFrame(t *testing.T, h *harness, p *pane) {
	t.Helper()
	if len(p.placed) == 0 || len(p.placed) > stressPlaced {
		t.Fatalf("a frame placed %d rows, want at most the %d rows of three viewports", len(p.placed), stressPlaced)
	}
	if rows, used := h.tr.geometry.Len(), h.tr.geometry.Used(); rows > 8*stressPlaced || used > document.GeometryBudget {
		t.Fatalf("the geometry cache holds %d rows in %d bytes, want at most %d rows within %d bytes", rows, used, 8*stressPlaced, document.GeometryBudget)
	}
}
