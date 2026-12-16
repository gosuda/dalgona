//go:build gui

package platform

import (
	"bytes"
	"os"
	"slices"
	"testing"

	giofont "gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/text"
	"github.com/d2lang/d2/d2renderers/d2fonts"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func bundledShaper(t *testing.T) *text.Shaper {
	t.Helper()
	faces, err := FontCollection()
	if err != nil {
		t.Fatal(err)
	}
	return text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
}

func shapeGlyphs(s *text.Shaper, face giofont.Typeface, weight theme.Weight, str string) []text.Glyph {
	return shapeStyledGlyphs(s, face, weight, giofont.Regular, str)
}

func shapeStyledGlyphs(s *text.Shaper, face giofont.Typeface, weight theme.Weight, style giofont.Style, str string) []text.Glyph {
	s.LayoutString(text.Parameters{
		Font:     giofont.Font{Typeface: face, Weight: FontWeight(weight), Style: style},
		PxPerEm:  fixed.I(16),
		MaxWidth: 1 << 20,
	}, str)
	var out []text.Glyph
	for g, ok := s.NextGlyph(); ok; g, ok = s.NextGlyph() {
		out = append(out, g)
	}
	return out
}

func advance(glyphs []text.Glyph) fixed.Int26_6 {
	var sum fixed.Int26_6
	for _, g := range glyphs {
		sum += g.Advance
	}
	return sum
}

func TestEachRegisteredWeightSelectsItsOwnHeavierFace(t *testing.T) {
	s := bundledShaper(t)
	ladders := []struct {
		face    giofont.Typeface
		weights []theme.Weight
	}{
		{TitleFace, []theme.Weight{theme.WeightTitle, theme.WeightControl, theme.WeightStrong}},
		{ProseFace, []theme.Weight{theme.WeightText, theme.WeightTitle, theme.WeightStrong}},
	}
	for _, ladder := range ladders {
		seen := map[text.GlyphID]theme.Weight{}
		var lighter fixed.Int26_6
		for _, w := range ladder.weights {
			glyphs := shapeGlyphs(s, ladder.face, w, "Dalgona working")
			if prev, dup := seen[glyphs[0].ID]; dup {
				t.Errorf("%s weight %d reuses the face of weight %d", ladder.face, w, prev)
			}
			seen[glyphs[0].ID] = w
			width := advance(glyphs)
			if width <= lighter {
				t.Errorf("%s weight %d is %v wide, not wider than the lighter weight at %v", ladder.face, w, width, lighter)
			}
			lighter = width
		}
	}
}

func TestProseFaceNumeralsHaveTabularAdvances(t *testing.T) {
	s := bundledShaper(t)
	for _, w := range []theme.Weight{theme.WeightText, theme.WeightTitle, theme.WeightStrong} {
		zero := advance(shapeGlyphs(s, ProseFace, w, "0"))
		if zero <= 0 {
			t.Fatalf("weight %d shapes 0 with advance %v", w, zero)
		}
		for _, digit := range "123456789" {
			if got := advance(shapeGlyphs(s, ProseFace, w, string(digit))); got != zero {
				t.Errorf("weight %d: digit %c advances %v, digit 0 advances %v; elapsed values, counts, and percentages need equal advances", w, digit, got, zero)
			}
		}
	}
}

func decoyShaper(t *testing.T) *text.Shaper {
	t.Helper()
	faces, err := FontCollection()
	if err != nil {
		t.Fatal(err)
	}
	decoy, err := opentype.Parse(pretendard700)
	if err != nil {
		t.Fatal(err)
	}
	decoyFace := giofont.FontFace{Font: giofont.Font{Typeface: "Decoy Hangul", Weight: FontWeight(theme.WeightTitle)}, Face: decoy}
	return text.NewShaper(text.NoSystemFonts(), text.WithCollection(append([]giofont.FontFace{decoyFace}, faces...)))
}

func glyphIDs(glyphs []text.Glyph) []text.GlyphID {
	ids := make([]text.GlyphID, len(glyphs))
	for i, g := range glyphs {
		ids[i] = g.ID
	}
	return ids
}

func TestHangulFollowsThePretendardFallback(t *testing.T) {
	s := decoyShaper(t)
	want := glyphIDs(shapeGlyphs(s, "Pretendard", theme.WeightTitle, "달고나"))
	if distinct := slices.Compact(slices.Sorted(slices.Values(want))); len(distinct) != 3 {
		t.Fatalf("Pretendard shapes 달고나 as %d distinct glyphs, want 3", len(distinct))
	}
	for _, face := range []giofont.Typeface{TitleFace, ProseFace} {
		if got := glyphIDs(shapeGlyphs(s, face, theme.WeightTitle, "달고나")); !slices.Equal(got, want) {
			t.Errorf("%s draws 달고나 from another face than Pretendard 600", face)
		}
	}
}

func TestHangulWeightsUseTheirOwnPretendardFace(t *testing.T) {
	s := decoyShaper(t)
	weights := map[text.GlyphID]theme.Weight{}
	for _, w := range []theme.Weight{theme.WeightText, theme.WeightTitle, theme.WeightStrong} {
		id := shapeGlyphs(s, ProseFace, w, "달")[0].ID
		if prev, dup := weights[id]; dup {
			t.Errorf("Hangul weight %d reuses the Pretendard face of weight %d", w, prev)
		}
		weights[id] = w
	}
}

func TestCodeFaceKeepsLatinAndHangulInTheirOwnFamilies(t *testing.T) {
	s := decoyShaper(t)
	for _, w := range []theme.Weight{theme.WeightText, theme.WeightTitle, theme.WeightStrong} {
		latin := shapeGlyphs(s, "Source Code Pro", w, "im")
		hangul := shapeGlyphs(s, "Pretendard", w, "달고나")
		want := append(glyphIDs(latin), glyphIDs(hangul)...)
		got := shapeGlyphs(s, CodeFace, w, "im달고나")
		if !slices.Equal(glyphIDs(got), want) {
			t.Errorf("weight %d: mixed code glyphs %v, want Source Code Pro then Pretendard %v", w, glyphIDs(got), want)
		}
		if len(got) < 2 || got[0].Advance <= 0 || got[0].Advance != got[1].Advance {
			t.Errorf("weight %d: mixed code does not keep one positive advance for i and m", w)
		}
	}
}

func TestProseEmphasisSelectsDistinctHankenItalics(t *testing.T) {
	s := bundledShaper(t)
	const sample = "IEmphasis"
	var previous []text.Glyph
	for _, w := range []theme.Weight{theme.WeightTitle, theme.WeightStrong} {
		regular := shapeGlyphs(s, ProseFace, w, sample)
		italic := shapeStyledGlyphs(s, ProseFace, w, giofont.Italic, sample)
		want := shapeStyledGlyphs(s, "Hanken Grotesk", w, giofont.Italic, sample)
		ids := glyphIDs(italic)
		if !slices.Equal(ids, glyphIDs(want)) || slices.Equal(ids, glyphIDs(previous)) || advance(italic) <= advance(previous) {
			t.Errorf("weight %d: emphasis did not select its own Hanken italic face: %v", w, ids)
		}
		slant, upright := italic[0].Bounds, regular[0].Bounds
		if slices.Equal(ids, glyphIDs(regular)) || slant.Max.X-slant.Min.X <= upright.Max.X-upright.Min.X {
			t.Errorf("weight %d: italic I must have a wider ink span than upright I: %v versus %v", w, italic[0].Bounds, regular[0].Bounds)
		}
		previous = italic
	}
}

func uprightGlyphs(t *testing.T, data []byte, w theme.Weight, sample string) []text.Glyph {
	t.Helper()
	face, err := opentype.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	ref := text.NewShaper(text.NoSystemFonts(), text.WithCollection([]giofont.FontFace{{
		Font: giofont.Font{Typeface: "Upright", Weight: FontWeight(w)}, Face: face,
	}}))
	return shapeGlyphs(ref, "Upright", w, sample)
}

func sameInkAndAdvance(a, b text.Glyph) bool {
	return a.Bounds == b.Bounds && a.Advance == b.Advance
}

func TestProseEmphasisKeepsHangulUpright(t *testing.T) {
	s := decoyShaper(t)
	const sample = "달고나"
	for w, data := range map[theme.Weight][]byte{
		theme.WeightTitle:  pretendard600,
		theme.WeightStrong: pretendard700,
	} {
		got := shapeStyledGlyphs(s, ProseFace, w, giofont.Italic, sample)
		want := uprightGlyphs(t, data, w, sample)
		if !slices.EqualFunc(got, want, sameInkAndAdvance) {
			t.Errorf("italic prose at %d: Hangul ink or advances differ from upright Pretendard %d", w, w)
		}
	}
}

func TestSemiboldCodeUsesBoldLatinAndSemiboldHangul(t *testing.T) {
	s := decoyShaper(t)
	got := shapeGlyphs(s, CodeFace, theme.WeightTitle, "im달고나")
	latin := uprightGlyphs(t, sourceCode700, theme.WeightStrong, "im")
	hangul := uprightGlyphs(t, pretendard600, theme.WeightTitle, "달고나")
	if !slices.EqualFunc(got, append(latin, hangul...), sameInkAndAdvance) {
		t.Error("semibold code ink or advances differ from Source Code Pro 700 followed by Pretendard 600")
	}
}

func TestProseAndFigureMeasurementsUseUprightHanken(t *testing.T) {
	s := bundledShaper(t)
	sans, _, _ := FigureFaces()
	for w, file := range map[theme.Weight]string{
		theme.WeightTitle:  "fontfaces/HankenGrotesk-600.ttf",
		theme.WeightStrong: "fontfaces/HankenGrotesk-700.ttf",
	} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(sans[int(w)], data) {
			t.Errorf("weight %d: figure measurements do not use %s", w, file)
		}
		const sample = "IEmphasis 0123456789"
		got := shapeGlyphs(s, ProseFace, w, sample)
		want := uprightGlyphs(t, data, w, sample)
		if !slices.EqualFunc(got, want, sameInkAndAdvance) {
			t.Errorf("weight %d: regular prose ink or advances differ from %s", w, file)
		}
	}
}

func TestIconFaceDrawsRegisteredGlyphs(t *testing.T) {
	s := bundledShaper(t)
	glyphs := shapeGlyphs(s, IconFace, theme.WeightText, "\U000F0874\U000F0E47\U000F0256")
	distinct := map[text.GlyphID]bool{}
	for _, g := range glyphs {
		distinct[g.ID] = true
	}
	if len(distinct) != 3 {
		t.Fatalf("icon face draws %d distinct shapes for three registered glyphs, want 3", len(distinct))
	}
}

func TestSourceCodeProIsTheD2FaceByteForByte(t *testing.T) {
	for _, face := range []struct {
		style d2fonts.FontStyle
		data  []byte
	}{{d2fonts.FONT_STYLE_REGULAR, sourceCode400}, {d2fonts.FONT_STYLE_BOLD, sourceCode700}} {
		want, ok := d2fonts.LookupFace(d2fonts.SourceCodePro.Font(0, face.style))
		if !ok || !bytes.Equal(face.data, want) {
			t.Errorf("bundled Source Code Pro %s differs from the face that D2 ships", face.style)
		}
	}
}

func TestCodeFaceEndsWithTheBundledSourceCodePro(t *testing.T) {
	s := bundledShaper(t)
	for _, w := range []theme.Weight{theme.WeightText, theme.WeightStrong} {
		want := glyphIDs(shapeGlyphs(s, "Source Code Pro", w, "func main() {}"))
		if got := glyphIDs(shapeGlyphs(s, CodeFace, w, "func main() {}")); !slices.Equal(got, want) {
			t.Errorf("weight %d: code text without a system monospace face draws %v, want the Source Code Pro glyphs %v", w, got, want)
		}
		if narrow, wide := advance(shapeGlyphs(s, CodeFace, w, "i")), advance(shapeGlyphs(s, CodeFace, w, "m")); narrow != wide {
			t.Errorf("weight %d: code text advances i by %v and m by %v; a code face keeps one advance", w, narrow, wide)
		}
	}
	if regular, bold := glyphIDs(shapeGlyphs(s, CodeFace, theme.WeightText, "a")), glyphIDs(shapeGlyphs(s, CodeFace, theme.WeightStrong, "a")); slices.Equal(regular, bold) {
		t.Error("bold code text reuses the regular Source Code Pro face")
	}
}
