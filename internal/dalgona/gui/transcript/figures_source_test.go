//go:build gui

package transcript

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func formulaBounds(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	h.frame()
	for _, n := range h.nodes {
		if strings.HasPrefix(n.Desc.Label, "formula: ") {
			return n.Desc.Bounds
		}
	}
	t.Fatalf("no display formula among %q", h.labels())
	return image.Rectangle{}
}

func TestWideDisplayFormulaScrollsInsideItsColumn(t *testing.T) {
	terms := make([]string, 60)
	for i := range terms {
		terms[i] = "x_{" + strconv.Itoa(i+1) + "}"
	}
	turn := assistantTurn("Before.\n\n$$" + strings.Join(terms, "+") + "$$\n")
	withTranscriptDeps(t, "", mathDeps(t), turn, func(t *testing.T, h *harness) {
		h.size = image.Pt(400, 900)
		if got := formulaBounds(t, h); got.Dx() >= 400 || got.Dx() <= 0 {
			t.Fatalf("formula bounds = %v, want a width inside the 400 pixel window", got)
		}
		h.click("Pan right formula")
		s := formulaState(h)
		if s == nil || s.zoom.pan <= 0 || s.zoom.over <= 0 {
			t.Fatalf("Pan right left the formula state %+v", s)
		}
		if got := formulaBounds(t, h); got.Dx() >= 400 {
			t.Fatalf("panned formula bounds = %v, want them inside the window", got)
		}
		h.click("Pan left formula")
		if s.zoom.pan != 0 {
			t.Fatalf("pan after Pan left = %d, want 0", s.zoom.pan)
		}
	})
}

func formulaState(h *harness) *figureState {
	var s *figureState
	for _, st := range h.tr.figures {
		if st.formula != nil {
			s = st
		}
	}
	return s
}

func savingDeps(deps Deps, dest string) Deps {
	deps.Save = func(context.Context, platform.DialogRequest) (platform.DialogResult, error) {
		return platform.DialogResult{Files: []string{dest}}, nil
	}
	return deps
}

func TestSaveSourceWritesTheExactFigureAndFormulaSource(t *testing.T) {
	dir := t.TempDir()
	figureDest, formulaDest := filepath.Join(dir, "figure.svg"), filepath.Join(dir, "formula.tex")
	withTranscriptLive(t, savingDeps(figureDeps(t, nil), figureDest), assistantTurn(zoomFigureTurn), func(t *testing.T, h *harness) {
		awaitFigure(t, h)
		h.click("Save source")
		h.settleUntil("Saved the svg source to " + figureDest)
	})
	got, err := os.ReadFile(figureDest)
	if want := "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"400\" height=\"40\"><rect width=\"400\" height=\"40\" fill=\"#204060\"/></svg>\n"; err != nil || string(got) != want {
		t.Fatalf("saved figure source %q, err %v; want the fence body %q", got, err, want)
	}
	withTranscriptDeps(t, "", savingDeps(mathDeps(t), formulaDest), assistantTurn("$$\\frac{x}{2}  $$\n"), func(t *testing.T, h *harness) {
		h.click("Save source")
		h.settleUntil("Saved the TeX source to " + formulaDest)
	})
	got, err = os.ReadFile(formulaDest)
	if want := "\\frac{x}{2}  "; err != nil || string(got) != want {
		t.Fatalf("saved formula source %q, err %v; want %q", got, err, want)
	}
}
