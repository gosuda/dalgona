package state

import (
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	benchTurns     = 20_000
	benchPageTurns = 100
)

func benchHistoryPages() []rpc.HistoryPage {
	pages := make([]rpc.HistoryPage, 0, benchTurns/benchPageTurns)
	for newest := benchTurns - 1; newest >= 0; newest -= benchPageTurns {
		page := rpc.HistoryPage{PathRevision: "path", NextCursor: "older"}
		for n := newest; n > newest-benchPageTurns; n-- {
			id := fmt.Sprintf("turn-%05d", n)
			page.Turns = append(page.Turns, historyTurn(id, "r", 0, true, id+"-user", id+"-agent", id+"-command"))
		}
		pages = append(pages, page)
	}
	pages[len(pages)-1].NextCursor = ""
	return pages
}

func benchOpenHistory(b *testing.B, pages []rpc.HistoryPage, turns int, complete bool) {
	b.Helper()
	b.ReportAllocs()
	for b.Loop() {
		p := newProjection(rpc.HistorySnapshot{HistoryID: "h", PathRevision: "path", StreamID: "s"}, 0)
		for _, page := range pages {
			if err := p.mergePage(page); err != nil {
				b.Fatal(err)
			}
		}
		if len(p.turns) != turns || p.complete != complete || p.turns[len(p.turns)-1].id != "turn-19999" || len(p.turns[0].items) != 3 {
			b.Fatalf("history holds %d turns, complete %v, newest %s", len(p.turns), p.complete, p.turns[len(p.turns)-1].id)
		}
	}
}

func BenchmarkOpenHistory(b *testing.B) {
	pages := benchHistoryPages()
	b.Run("first-page", func(b *testing.B) { benchOpenHistory(b, pages[:1], benchPageTurns, false) })
	b.Run("all-pages", func(b *testing.B) { benchOpenHistory(b, pages, benchTurns, true) })
}
