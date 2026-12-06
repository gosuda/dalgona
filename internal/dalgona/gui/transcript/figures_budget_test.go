//go:build gui

package transcript

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

const tiledFigureTurn = "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"40\" height=\"40\"><radialGradient id=\"r\" gradientUnits=\"userSpaceOnUse\" cx=\"20\" cy=\"20\" r=\"20\"><stop offset=\"0\" stop-color=\"#ff0000\"/><stop offset=\"1\" stop-color=\"#0000ff\"/></radialGradient><rect width=\"40\" height=\"40\" fill=\"url(#r)\"/></svg>\n```"

func tiledState(pixels int, seen uint64) *figureState {
	list := &figure.List{Width: 1, Height: 1}
	if pixels > 0 {
		list.Tiles = []figure.Tile{{Width: pixels, Height: 1, Pix: make([]byte, 4*pixels)}}
	}
	return &figureState{seen: seen, job: 7, canvas: figure.NewCanvas(list, nil, figure.Faces{})}
}

func TestWindowTextureBudgetDropsTheLeastRecentlySeenTiledCanvases(t *testing.T) {
	oldest, older, newest, plain := tiledState(10, 1), tiledState(10, 2), tiledState(10, 3), tiledState(0, 0)
	tr := &Transcript{figures: map[document.Key]*figureState{{Hash: 1}: oldest, {Hash: 2}: newest, {Hash: 3}: older, {Hash: 4}: plain}}
	tr.trimTextures(100)
	if oldest.canvas != nil || oldest.job != 0 {
		t.Fatalf("120 texture bytes in a 100-byte window kept the least recently seen canvas (job %d)", oldest.job)
	}
	if older.canvas == nil || newest.canvas == nil || plain.canvas == nil {
		t.Fatalf("the budget dropped more than it needed: older=%v newest=%v untiled=%v", older.canvas != nil, newest.canvas != nil, plain.canvas != nil)
	}
}

func TestEvictedFigureTilesLeaveTheWindowAndRenderAgain(t *testing.T) {
	deps := figureDeps(t, nil)
	withTranscriptLive(t, deps, assistantTurn(tiledFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		s := onlyFigure(t, h)
		first := s.canvas
		if len(first.List.Tiles) == 0 {
			t.Fatal("the radial gradient fixture produced no raster tile")
		}
		if !deps.Figures.Holds(s.key) {
			t.Fatal("the hub does not hold the rendered figure")
		}
		ledger := figure.SharedPixels
		if err := ledger.Charge(t, ledger.Limit(), func() {}); err != nil {
			t.Fatal(err)
		}
		ledger.Discharge(t)
		if deps.Figures.Holds(s.key) {
			t.Fatal("a full shared pixel ledger kept the figure tiles")
		}
		h.frame()
		if s.canvas == first {
			t.Fatal("the window kept drawing tiles that the shared pixel ledger evicted")
		}
		waitFor(t, "the evicted figure to render again", func() bool {
			h.frame()
			return s.canvas != nil && h.has("svg figure")
		})
	})
}
