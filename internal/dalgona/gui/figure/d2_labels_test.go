package figure

import (
	"bytes"
	"context"
	"image/color"
	"image/png"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/d2lang/d2/d2compiler"
	"github.com/d2lang/d2/lib/log"
)

func runsWith(l *List, keep func(TextRun) bool) []TextRun {
	var out []TextRun
	for _, c := range l.Chunks {
		for _, r := range c.Runs {
			if keep(r) {
				out = append(out, r)
			}
		}
	}
	return out
}

func chunkOf(l *List, text string) (TextChunk, bool) {
	for _, c := range l.Chunks {
		for _, r := range c.Runs {
			if strings.Contains(r.Text, text) {
				return c, true
			}
		}
	}
	return TextChunk{}, false
}

var markdownRunChecks = []struct {
	name string
	keep func(TextRun) bool
}{
	{"heading at twice the body size", func(r TextRun) bool { return strings.Contains(r.Text, "Title") && r.Size == 32 && r.Weight == 700 }},
	{"strong run", func(r TextRun) bool { return r.Text == "bold" && r.Weight == 700 && !r.Italic }},
	{"emphasis run", func(r TextRun) bool { return r.Text == "slanted" && r.Italic }},
	{"inline code run", func(r TextRun) bool { return r.Text == "code" && r.Face == FaceMono }},
	{"list bullets", func(r TextRun) bool { return r.Text == "•" }},
	{"edge emphasis", func(r TextRun) bool { return r.Text == "edge" && r.Italic }},
}

func TestD2RendersMarkdownLabelsNatively(t *testing.T) {
	source := "doc: |md\n# Title 제목\nSome **bold** and *slanted* words with `code`\n\n- one\n- two\n|\ndoc -> end: |md *edge*|\nend\n"
	l, err := renderWith(t, newEngines(testFonts()), KindD2, source, testTheme)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
	requireLabels(t, l, "Title 제목", "bold", "slanted", "code", "one", "two", "edge")
	for _, c := range markdownRunChecks {
		if len(runsWith(l, c.keep)) == 0 {
			t.Errorf("display list lacks the %s", c.name)
		}
	}
	if got := len(runsWith(l, func(r TextRun) bool { return r.Text == "•" })); got != 2 {
		t.Errorf("list bullets = %d, want 2", got)
	}
	title, _ := chunkOf(l, "Title")
	body, _ := chunkOf(l, "bold")
	first, _ := chunkOf(l, "one")
	if !(title.Origin.Y < body.Origin.Y && body.Origin.Y < first.Origin.Y) {
		t.Errorf("block baselines %g, %g, %g do not descend in source order", title.Origin.Y, body.Origin.Y, first.Origin.Y)
	}
	requireChunksInsideFigure(t, l)
}

func requireChunksInsideFigure(t *testing.T, l *List) {
	t.Helper()
	for _, c := range l.Chunks {
		if c.Origin.X < 0 || c.Origin.Y < 0 || c.Origin.X > l.Width || c.Origin.Y > l.Height {
			t.Errorf("label chunk at %+v lies outside the %gx%g figure", c.Origin, l.Width, l.Height)
		}
	}
}

func TestD2RendersLaTeXLabelsAsMathOutlines(t *testing.T) {
	l, err := renderWith(t, newEngines(testFonts()), KindD2, "f: |latex\n\\frac{a}{b}\n|\n", testTheme)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(l.Labels, "|"), `\frac{a}{b}`) {
		t.Fatalf("labels %q lack the formula source", l.Labels)
	}
	bar, glyphs := fractionParts(l)
	if bar.Width() == 0 {
		t.Fatal("formula has no fraction bar")
	}
	above, below := glyphsAroundBar(bar, glyphs)
	if above != 1 || below != 1 {
		t.Fatalf("glyphs above and below the fraction bar = %d and %d, want 1 and 1", above, below)
	}
}

func glyphsAroundBar(bar Rect, glyphs []Rect) (int, int) {
	above, below := 0, 0
	for _, g := range glyphs {
		mid := (g.Min.X + g.Max.X) / 2
		if mid < bar.Min.X || mid > bar.Max.X {
			continue
		}
		switch {
		case g.Max.Y <= bar.Min.Y:
			above++
		case g.Min.Y >= bar.Max.Y:
			below++
		}
	}
	return above, below
}

func fractionParts(l *List) (Rect, []Rect) {
	var bar Rect
	var glyphs []Rect
	for _, o := range opsOf(l, OpFill) {
		r := pathBounds(l.Paths[o.Index])
		if r.Width() > 4*r.Height() && r.Height() < 3 {
			bar = r
			continue
		}
		if r.Width() < 40 && r.Height() < 40 {
			glyphs = append(glyphs, r)
		}
	}
	return bar, glyphs
}

func rgbaMatches(c color.RGBA, want [3]float64) bool {
	return math.Abs(float64(c.R)/255-want[0]) < 1.5/255 &&
		math.Abs(float64(c.G)/255-want[1]) < 1.5/255 &&
		math.Abs(float64(c.B)/255-want[2]) < 1.5/255
}

func countBackdropSamples(t *testing.T, l *List, wantMultiply, wantNormal [3]float64) (int, int) {
	t.Helper()
	var buf bytes.Buffer
	if err := WritePNG(&buf, l, testFaces(t), 1); err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	multiplied, blended := 0, 0
	b := img.Bounds()
	for y := b.Min.Y + 1; y < b.Max.Y; y += 6 {
		for x := b.Min.X + 1; x < b.Max.X; x += 6 {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			if rgbaMatches(c, wantMultiply) {
				multiplied++
			}
			if rgbaMatches(c, wantNormal) {
				blended++
			}
		}
	}
	return multiplied, blended
}

func TestD2SequenceGroupMultipliesItsBackdrop(t *testing.T) {
	theme := testTheme
	theme.Canvas = Color{R: 0xC0, G: 0xC0, B: 0xC0, A: 0xFF}
	theme.Tone = Color{R: 0x80, G: 0x40, B: 0xC0, A: 0xFF}
	theme.Surface = Color{R: 0x40, G: 0xC0, B: 0x40, A: 0xFF}
	l, err := renderWith(t, newEngines(testFonts()), KindD2, "shape: sequence_diagram\nalice -> bob: hi\ng: grp {\n  alice -> bob: inside\n}\n", theme)
	if err != nil {
		t.Fatal(err)
	}
	canvas, tone := theme.Canvas, theme.Tone
	multiply := func(c uint8, s uint8) float64 { return float64(c) / 255 * (1 - 0.5*(1-float64(s)/255)) }
	normal := func(c uint8, s uint8) float64 { return 0.5*float64(c)/255 + 0.5*float64(s)/255 }
	wantMultiply := [3]float64{multiply(canvas.R, tone.R), multiply(canvas.G, tone.G), multiply(canvas.B, tone.B)}
	wantNormal := [3]float64{normal(canvas.R, tone.R), normal(canvas.G, tone.G), normal(canvas.B, tone.B)}
	multiplied, blended := countBackdropSamples(t, l, wantMultiply, wantNormal)
	if multiplied == 0 || blended != 0 {
		t.Fatalf("group samples: %d multiplied, %d normally blended; want only multiplied", multiplied, blended)
	}
}

func TestD2MeasuresHangulLabelsWithTheFacesThatDrawThem(t *testing.T) {
	const source = "a: 가나다라마바사 한글 label\nb: 받는 상자\na -> b: 연결 라벨 edge\nt: 결제 Settlement Ledger Records {shape: sql_table; id: int}\nc: 클래스 Class {shape: class; +field: int}\n"
	faces := testFaces(t)
	l, err := renderWith(t, newEngines(testFonts()), KindD2, source, testTheme)
	if err != nil {
		t.Fatal(err)
	}
	graph, _, err := d2compiler.Compile("figure.d2", strings.NewReader(source), &d2compiler.CompileOptions{FS: refusedFS{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layoutD2(log.With(context.Background(), slog.New(slog.DiscardHandler)), graph, newRichLabels(faces, nil, nil)); err != nil {
		t.Fatal(err)
	}
	measured := map[string]int{}
	for _, obj := range graph.Objects {
		measured[obj.Label.Value] = obj.LabelDimensions.Width
	}
	for _, edge := range graph.Edges {
		measured[edge.Label.Value] = edge.LabelDimensions.Width
	}
	for text, width := range measured {
		runs := runsWith(l, func(r TextRun) bool { return r.Text == text })
		if len(runs) != 1 {
			t.Fatalf("D2 drew %d runs of %q, want 1", len(runs), text)
		}
		r := runs[0]
		drawn := faces.Face(int(r.Weight), r.Face == FaceMono).MeasureText(r.Text, r.Size).Width
		if want := int(math.Ceil(float64(drawn))); width != want {
			t.Errorf("D2 measured %q %d px wide; the weight %d face that draws it is %d px wide", text, width, r.Weight, want)
		}
	}
}
