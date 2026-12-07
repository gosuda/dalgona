//go:build gui

package figure

import (
	"math"
	"testing"

	giofont "gioui.org/font"
	"gioui.org/text"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const canvasFitTolerance = 0.5

func canvasWidth(s *text.Shaper, face giofont.Typeface, weight int, sample string) float64 {
	s.LayoutString(text.Parameters{
		Font:     giofont.Font{Typeface: face, Weight: giofont.Weight(weight - 400)},
		PxPerEm:  fixed.I(16),
		MaxWidth: 1 << 20,
	}, sample)
	var sum fixed.Int26_6
	for g, ok := s.NextGlyph(); ok; g, ok = s.NextGlyph() {
		sum += g.Advance
	}
	return float64(sum) / 64
}

func TestTextFacesMeasureWhatTheCanvasDraws(t *testing.T) {
	collection, err := platform.FontCollection()
	if err != nil {
		t.Fatal(err)
	}
	s := text.NewShaper(text.NoSystemFonts(), text.WithCollection(collection))
	sans, mono, hangul := platform.FigureFaces()
	faces, err := NewTextFaces(Fonts{Sans: sans, Mono: mono, Hangul: hangul})
	if err != nil {
		t.Fatal(err)
	}
	samples := []string{"Dalgona renders figures", "한글 라벨이 들어간 상자", "Hangul 가나다라마바사 mixed", "func 함수() {}"}
	for _, face := range []struct {
		typeface giofont.Typeface
		mono     bool
	}{{platform.ProseFace, false}, {platform.FigureCodeFace, true}} {
		for _, weight := range []int{300, 400, 500, 600, 650, 700, 900} {
			for _, sample := range samples {
				drawn := canvasWidth(s, face.typeface, weight, sample)
				measured := float64(faces.Face(weight, face.mono).MeasureText(sample, 16).Width)
				if math.Abs(drawn-measured) > canvasFitTolerance {
					t.Errorf("%s weight %d %q: the figure faces measure %.3f px, the canvas draws %.3f px; the tolerance is %.1f px", face.typeface, weight, sample, measured, drawn, canvasFitTolerance)
				}
			}
		}
	}
}
