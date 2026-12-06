//go:build gui

package transcript

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

func denseD2() string {
	var b strings.Builder
	for i := range figure.GraphEdgeLimit {
		fmt.Fprintf(&b, "n%d -> n%d\n", (i*7919)%figure.GraphNodeLimit, (i*104729+13)%figure.GraphNodeLimit)
	}
	return b.String()
}

func saturateFigureQueue(t *testing.T, sup *figure.Supervisor) {
	t.Helper()
	req := figure.Request{Document: "other", Revision: 1, Kind: figure.KindD2, Source: []byte(denseD2()), Scale: 1, Viewport: [2]float64{640, 640}}
	for i := range figure.PendingJobLimit {
		if _, _, err := sup.Render(req); err != nil {
			t.Fatalf("queue fill %d: %v", i, err)
		}
		req.Kind, req.Source = figure.KindSVG, fmt.Appendf(nil, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%d\" height=\"1\"/>", i+1)
	}
}

func showsSource(h *harness, fragment string) bool {
	for _, l := range h.labels() {
		if strings.Contains(l, fragment) {
			return true
		}
	}
	return false
}

func TestSaturatedFigureQueueShowsWaitingToRenderAndKeepsTheSource(t *testing.T) {
	deps := figureDeps(t, nil)
	withTranscriptLive(t, deps, assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		saturateFigureQueue(t, deps.Figures.Supervisor)
		h.size = image.Pt(700, 900)
		h.frame()
		if !h.has("Waiting to render") || h.has("svg figure") {
			t.Fatalf("a figure refused by the full queue shows %q, want the status Waiting to render and no figure", h.labels())
		}
		if !showsSource(h, "<rect width=\"400\"") {
			t.Fatalf("the waiting figure hides its source: %q", h.labels())
		}
		waitFor(t, "the waiting figure to render after the queue drains", func() bool {
			h.frame()
			return h.has("svg figure")
		})
		if h.has("Waiting to render") {
			t.Fatalf("the rendered figure still shows the waiting status: %q", h.labels())
		}
	})
}

func TestRenderedFigureShowsItsLanguageLabel(t *testing.T) {
	withTranscriptLive(t, figureDeps(t, nil), assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		if !h.has("svg") {
			t.Fatalf("the rendered figure shows no language label among %q", h.labels())
		}
	})
}
