//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"
)

const multiLineFigureTurn = "Before diagram.\n\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"120\">\n<rect x=\"0\" y=\"0\" width=\"400\" height=\"120\" fill=\"#204060\"/>\n<rect x=\"20\" y=\"20\" width=\"120\" height=\"80\" fill=\"#DA702C\"/>\n<rect x=\"180\" y=\"20\" width=\"120\" height=\"80\" fill=\"#9D4310\"/>\n</svg>\n```\n\nAfter diagram."

func TestLoadingFigureReservesVerticalHeightAndSuppressesSourceRows(t *testing.T) {
	deps := figureDeps(t, nil)
	withTranscriptLive(t, deps, assistantTurn(multiLineFigureTurn), func(t *testing.T, h *harness) {
		h.size = image.Pt(800, 900)
		awaitFigure(t, h)
		s := onlyFigure(t, h)
		if s.reservedHeight <= 0 {
			t.Fatalf("rendered figure did not record reservedHeight: %d", s.reservedHeight)
		}
		afterRendered := labelTop(t, h, "After diagram.")
		beforeRendered := labelTop(t, h, "Before diagram.")
		renderedGap := afterRendered - beforeRendered
		s.canvas = nil
		s.job = 999999
		h.frame()
		if showsSource(h, "<rect x=\"20\"") {
			t.Fatalf("loading figure exposed raw source rows instead of suppressing them: %q", h.labels())
		}
		if !h.has("Rendering the svg figure") {
			t.Fatalf("loading figure lacks placeholder status label: %q", h.labels())
		}
		afterLoading := labelTop(t, h, "After diagram.")
		beforeLoading := labelTop(t, h, "Before diagram.")
		if loadingGap := afterLoading - beforeLoading; loadingGap != renderedGap {
			t.Fatalf("loading gap = %d px, rendered gap = %d px; expected 0 px vertical jump", loadingGap, renderedGap)
		}
	})
}

func TestParseSVGDimensionsAndDefaultReserve(t *testing.T) {
	w, h, ok := parseSVGDimensions(`<svg xmlns="http://www.w3.org/2000/svg" width="400" height="120"></svg>`)
	if !ok || w != 400 || h != 120 {
		t.Fatalf("explicit width/height = (%v, %v, %v), want (400, 120, true)", w, h, ok)
	}
	w, h, ok = parseSVGDimensions(`<svg viewBox="0 0 300 150"></svg>`)
	if !ok || w != 300 || h != 150 {
		t.Fatalf("viewBox = (%v, %v, %v), want (300, 150, true)", w, h, ok)
	}
	if _, _, ok := parseSVGDimensions(`graph TD; A-->B`); ok {
		t.Fatal("non-SVG source unexpectedly parsed SVG dimensions")
	}
}

func labelTop(t *testing.T, h *harness, fragment string) int {
	t.Helper()
	for _, n := range h.nodes {
		if strings.Contains(n.Desc.Label, fragment) {
			return n.Desc.Bounds.Min.Y
		}
	}
	t.Fatalf("no label containing %q among %q", fragment, h.labels())
	return 0
}
