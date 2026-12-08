//go:build gui

package terminal

import (
	"image"
	"image/color"
	"slices"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

func testPalette() Palette {
	return Palette{
		Foreground: color.NRGBA{R: 0xce, G: 0xcd, B: 0xc3, A: 0xff},
		Background: color.NRGBA{R: 0x11, G: 0x11, B: 0x13, A: 0xff},
		Cursor:     color.NRGBA{R: 0xce, G: 0xcd, B: 0xc3, A: 0xff},
		Selection:  color.NRGBA{R: 0x21, G: 0x22, B: 0x25, A: 0xff},
		Boundary:   color.NRGBA{R: 0x36, G: 0x3a, B: 0x3f, A: 0xff},
		ANSI: [16]color.NRGBA{
			{R: 0x11, G: 0x11, B: 0x13, A: 0xff},
			{R: 0xe8, G: 0x70, B: 0x5f, A: 0xff},
			{R: 0x87, G: 0x9a, B: 0x39, A: 0xff},
			{R: 0xd0, G: 0xa2, B: 0x15, A: 0xff},
			{R: 0x66, G: 0xa0, B: 0xc8, A: 0xff},
			{R: 0xe4, G: 0x7d, B: 0xa8, A: 0xff},
			{R: 0x3a, G: 0xa9, B: 0x9f, A: 0xff},
			{R: 0xce, G: 0xcd, B: 0xc3, A: 0xff},
			{R: 0x6f, G: 0x6e, B: 0x69, A: 0xff},
			{R: 0xf8, G: 0x9a, B: 0x8a, A: 0xff},
			{R: 0xa0, G: 0xaf, B: 0x54, A: 0xff},
			{R: 0xd0, G: 0xa2, B: 0x15, A: 0xff},
			{R: 0x66, G: 0xa0, B: 0xc8, A: 0xff},
			{R: 0xe4, G: 0x7d, B: 0xa8, A: 0xff},
			{R: 0x3a, G: 0xa9, B: 0x9f, A: 0xff},
			{R: 0xff, G: 0xfc, B: 0xf0, A: 0xff},
		},
	}
}

func testContext() layout.Context {
	return layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(2000, 2000)),
	}
}

func testPainter() Painter {
	return Painter{
		Shaper:   text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection())),
		Palette:  testPalette(),
		Font:     font.Font{Typeface: "Go Mono"},
		TextSize: 14,
	}
}

func TestPainterSizesTheGridFromTheMonospaceAdvance(t *testing.T) {
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	face := font.Font{Typeface: "Go Mono"}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(2000, 2000))}
	shaper.LayoutString(text.Parameters{Font: face, PxPerEm: fixed.I(14), MaxLines: 1, MaxWidth: 1 << 24}, "MMMMMMMMMM")
	var advance fixed.Int26_6
	var height int
	for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
		advance += g.Advance
		height = (g.Ascent + g.Descent).Ceil()
	}
	cell := (advance / 10).Ceil()
	replica := replicaOf(t, 20, 5, "\x1b[1;31mbold\x1b[0m 漢字 \x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\")
	var view View
	replica.Window(&view, replica.ScreenTop(), 5)
	view.Selection, view.HasSelection = replica.Extent(Selection{Anchor: Point{0, 0}, Head: Point{0, 3}}), true
	painter := Painter{Shaper: shaper, Font: face, TextSize: 14}
	dims := painter.Layout(gtx, &view)
	if want := image.Pt(20*cell, 5*height); dims.Size != want {
		t.Fatalf("grid size = %v, want %v", dims.Size, want)
	}
}

func TestPainterBatchesBackgroundAndSelectionRuns(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 40, 5,
		"\x1b[41mAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\x1b[0m\r\n"+
			"\x1b[41ma漢字b\x1b[0m  \x1b[44mCD\x1b[0m\r\n"+
			"01234567890123456789\r\n"+
			"plain row")
	var view View
	replica.Window(&view, replica.ScreenTop(), 5)
	view.Cursor.Visible = false
	view.Selection = replica.Extent(Selection{Anchor: Point{2, 3}, Head: Point{2, 17}})
	view.HasSelection = true

	gtx := testContext()
	p.Layout(gtx, &view)
	if p.stats.bgRects != 4 {
		t.Fatalf("bgRects = %d, want 4 batched background rects", p.stats.bgRects)
	}
	checkBgRuns(t, "row 0", appendBackgroundRuns(nil, &p.Palette, view.Lines[0], rowSelection{}), []bgRun{
		{start: 0, end: 40, color: p.Palette.ANSI[1]},
	})
	checkBgRuns(t, "row 1", appendBackgroundRuns(nil, &p.Palette, view.Lines[1], rowSelection{}), []bgRun{
		{start: 0, end: 6, color: p.Palette.ANSI[1]},
		{start: 8, end: 10, color: p.Palette.ANSI[4]},
	})
	checkBgRuns(t, "row 2", appendBackgroundRuns(nil, &p.Palette, view.Lines[2], rowSelectionFor(&view, view.Lines[2])), []bgRun{
		{start: 3, end: 18, color: p.Palette.Selection},
	})
	checkBgRuns(t, "row 3", appendBackgroundRuns(nil, &p.Palette, view.Lines[3], rowSelection{}), nil)
}

func checkBgRuns(t *testing.T, name string, got, want []bgRun) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s bg runs = %+v, want %+v", name, got, want)
	}
}

func TestPainterBatchesGlyphRunsAndPreservesWideAlignment(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 30, 3, "\x1b[1;31mbold\x1b[0m a漢字b \x1b[3mital\x1b[0m")
	var view View
	replica.Window(&view, replica.ScreenTop(), 3)
	view.Cursor.Visible = false

	gtx := testContext()
	p.Layout(gtx, &view)
	if p.stats.glyphRuns != 3 {
		t.Fatalf("glyphRuns = %d, want 3 batched style runs", p.stats.glyphRuns)
	}

	runs := appendGlyphRuns(nil, &p.Palette, view.Lines[0], rowCursor{})
	checkGlyphRunSpan(t, &p.Palette, runs)
	em := rowEmitter{gtx: gtx, p: &p, m: p.rowCache().metricsFor(&p, gtx)}
	checkWideColumns(t, em, view.Lines[0], runs[1], []int{5, 6, 8, 10})
	checkBundledHangulAlignment(t, gtx)
}

func checkGlyphRunSpan(t *testing.T, pal *Palette, runs []glyphRun) {
	t.Helper()
	want := []glyphRun{
		{start: 0, end: 4, style: glyphStyle{fg: pal.ANSI[1], bold: true}},
		{start: 5, end: 11, style: glyphStyle{fg: pal.Foreground}},
		{start: 12, end: 16, style: glyphStyle{fg: pal.Foreground, italic: true}},
	}
	if !slices.Equal(runs, want) {
		t.Fatalf("runs = %+v, want %+v", runs, want)
	}
}

func checkWideColumns(t *testing.T, em rowEmitter, line Line, run glyphRun, wantCols []int) {
	t.Helper()
	glyphs, rtl := em.shapeGlyphRun(nil, line, run)
	if rtl {
		t.Fatal("unexpected RTL fallback")
	}
	if len(glyphs) != len(wantCols) {
		t.Fatalf("shaped glyphs = %d, want %d", len(glyphs), len(wantCols))
	}
	for i, col := range wantCols {
		if wantX := fixed.I(col * em.m.size.X); glyphs[i].X != wantX {
			t.Fatalf("glyph[%d].X = %v, want %v (col %d)", i, glyphs[i].X, wantX, col)
		}
	}
}

func checkBundledHangulAlignment(t *testing.T, gtx layout.Context) {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatalf("platform.NewShaper: %v", err)
	}
	p := Painter{
		Shaper:   shaper,
		Palette:  testPalette(),
		Font:     font.Font{Typeface: platform.CodeFace},
		TextSize: 13,
	}
	rep := replicaOf(t, 20, 2, "a한글b")
	var view View
	rep.Window(&view, rep.ScreenTop(), 2)
	view.Cursor.Visible = false
	runs := appendGlyphRuns(nil, &p.Palette, view.Lines[0], rowCursor{})
	if len(runs) != 1 {
		t.Fatalf("hangul runs = %d, want 1", len(runs))
	}
	em := rowEmitter{gtx: gtx, p: &p, m: p.rowCache().metricsFor(&p, gtx)}
	checkWideColumns(t, em, view.Lines[0], runs[0], []int{0, 1, 3, 5})
}

func TestPainterKeepsCellAlignmentAcrossCombiningClustersAndRTL(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 20, 2, "e\u0301x")
	var view View
	replica.Window(&view, replica.ScreenTop(), 2)
	view.Cursor.Visible = false
	gtx := testContext()
	m := p.rowCache().metricsFor(&p, gtx)

	runs := appendGlyphRuns(nil, &p.Palette, view.Lines[0], rowCursor{})
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	glyphs, rtl := rowEmitter{gtx: gtx, p: &p, m: m}.shapeGlyphRun(nil, view.Lines[0], runs[0])
	if rtl || len(glyphs) < 2 {
		t.Fatalf("combining cluster shaped = %d rtl=%v", len(glyphs), rtl)
	}
	if last := glyphs[len(glyphs)-1]; last.X != fixed.I(m.size.X) {
		t.Fatalf("cell after combining cluster X = %v, want %v", last.X, fixed.I(m.size.X))
	}

	rtlView := View{
		Columns: 10,
		Lines: []Line{{
			ID: 0,
			Cells: []vtstate.Cell{
				{Text: "ש", Width: 1},
				{Text: "ל", Width: 1},
				{Text: "ו", Width: 1},
				{Text: "ם", Width: 1},
			},
		}},
	}
	p.Layout(gtx, &rtlView)
	if p.stats.glyphRuns == 0 {
		t.Fatal("expected RTL fallback to emit glyph draws")
	}
}

func TestPainterBatchesDecorationsAndPreservesAttributes(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 40, 3,
		"\x1b]8;;https://example.com\x1b\\click here\x1b]8;;\x1b\\ "+
			"\x1b[9mstruck out\x1b[0m "+
			"\x1b[4:2;58:2:10:20:30mdbl漢\x1b[0m")
	var view View
	replica.Window(&view, replica.ScreenTop(), 3)
	view.Cursor.Visible = false

	gtx := testContext()
	p.Layout(gtx, &view)
	if p.stats.decorRects != 4 {
		t.Fatalf("decorRects = %d, want 4", p.stats.decorRects)
	}
	checkDecorationRuns(t, &p.Palette, view.Lines[0])
	checkColorAttributes(t, &p.Palette)
}

func checkDecorationRuns(t *testing.T, pal *Palette, line Line) {
	t.Helper()
	underlines := appendUnderlineRuns(nil, pal, line, rowCursor{})
	wantUL := []decorRun{
		{start: 0, end: 10, color: pal.Foreground},
		{start: 22, end: 27, double: true, color: color.NRGBA{R: 10, G: 20, B: 30, A: 0xff}},
	}
	if !slices.Equal(underlines, wantUL) {
		t.Fatalf("underlines = %+v, want %+v", underlines, wantUL)
	}
	strikes := appendStrikeRuns(nil, pal, line, rowCursor{})
	wantST := []decorRun{{start: 11, end: 21, color: pal.Foreground}}
	if !slices.Equal(strikes, wantST) {
		t.Fatalf("strikes = %+v, want %+v", strikes, wantST)
	}
}

func checkColorAttributes(t *testing.T, pal *Palette) {
	t.Helper()
	rep := replicaOf(t, 20, 2, "\x1b[7mrev\x1b[0m\x1b[2mfnt\x1b[0m\x1b[8mhid\x1b[0m")
	var view View
	rep.Window(&view, rep.ScreenTop(), 2)
	view.Cursor = vtstate.CursorState{Column: 1, Row: 0, Visible: true, Shape: vtstate.CursorBlock}
	view.CursorLine = view.Lines[0].ID

	runs := appendGlyphRuns(nil, pal, view.Lines[0], rowCursorFor(&view, view.Lines[0].ID))
	wantFGs := []color.NRGBA{
		pal.Background,
		pal.Foreground,
		pal.Background,
		blend(pal.Foreground, pal.Background),
		pal.Background,
	}
	if len(runs) != len(wantFGs) {
		t.Fatalf("attr runs = %d, want %d", len(runs), len(wantFGs))
	}
	for i, want := range wantFGs {
		if runs[i].style.fg != want {
			t.Fatalf("attr run[%d] fg = %v, want %v", i, runs[i].style.fg, want)
		}
	}
}

func captureRowCalls(p *Painter, gtx layout.Context, v *View) []op.CallOp {
	cache := p.rowCache()
	style := p.styleKey(gtx, v.Columns)
	calls := make([]op.CallOp, len(v.Lines))
	for i, line := range v.Lines {
		calls[i], _ = cache.callFor(rowCacheKey{lineID: line.ID, style: style})
	}
	return calls
}

func checkCallIdentity(t *testing.T, name string, a, b []op.CallOp) {
	t.Helper()
	if !slices.Equal(a, b) {
		t.Fatalf("%s: CallOp slices diverged", name)
	}
}

func checkFrameHits(t *testing.T, name string, got paintStats, hits, misses int) {
	t.Helper()
	if got.hits != hits || got.misses != misses {
		t.Fatalf("%s: stats = %+v, want %d hits %d misses", name, got, hits, misses)
	}
}

func TestPainterRowMacroCacheHitsAndIdentity(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 20, 5, "row-0\r\nrow-1\r\nrow-2\r\nrow-3\r\nrow-4")
	var view View
	replica.Window(&view, replica.ScreenTop(), 5)
	gtx := testContext()

	p.Layout(gtx, &view)
	checkFrameHits(t, "cold frame", p.stats, 0, 5)
	calls1 := captureRowCalls(&p, gtx, &view)
	if slices.Contains(calls1, op.CallOp{}) {
		t.Fatal("non-empty row produced zero CallOp")
	}

	gtx.Reset()
	p.Layout(gtx, &view)
	checkFrameHits(t, "warm frame", p.stats, 5, 0)
	if p.stats.glyphRuns != 0 {
		t.Fatalf("warm frame emitted %d glyphRuns, want 0", p.stats.glyphRuns)
	}
	checkCallIdentity(t, "warm hit", calls1, captureRowCalls(&p, gtx, &view))

	reassigned := Painter{Shaper: p.Shaper, Palette: p.Palette, Font: p.Font, TextSize: p.TextSize}
	gtx.Reset()
	reassigned.Layout(gtx, &view)
	checkFrameHits(t, "reassigned Painter", reassigned.stats, 5, 0)
	checkCallIdentity(t, "reassigned hit", calls1, captureRowCalls(&reassigned, gtx, &view))

	if allocs := testing.AllocsPerRun(5, func() {
		gtx.Reset()
		reassigned.Layout(gtx, &view)
	}); allocs != 0 {
		t.Fatalf("warm frame allocs = %v, want 0", allocs)
	}
}

type dirtyStep struct {
	name       string
	mutate     func()
	wantHits   int
	wantMisses int
	dirty      map[int]bool
}

func runDirtySteps(t *testing.T, p *Painter, gtx layout.Context, view *View, steps []dirtyStep) []op.CallOp {
	t.Helper()
	prev := captureRowCalls(p, gtx, view)
	for _, step := range steps {
		step.mutate()
		gtx.Reset()
		p.Layout(gtx, view)
		if p.stats.hits != step.wantHits || p.stats.misses != step.wantMisses {
			t.Fatalf("%s: stats = %+v, want %d hits %d misses", step.name, p.stats, step.wantHits, step.wantMisses)
		}
		next := captureRowCalls(p, gtx, view)
		checkDirtyCalls(t, step.name, prev, next, step.dirty)
		prev = next
	}
	return prev
}

func checkDirtyCalls(t *testing.T, name string, prev, next []op.CallOp, dirty map[int]bool) {
	t.Helper()
	for i := range next {
		if dirty[i] && next[i] == prev[i] {
			t.Fatalf("%s: dirty row %d kept stale CallOp", name, i)
		}
		if !dirty[i] && next[i] != prev[i] {
			t.Fatalf("%s: clean row %d lost CallOp identity", name, i)
		}
	}
}

func TestPainterInvalidatesOnlyDirtyRows(t *testing.T) {
	p := testPainter()
	replica := replicaOf(t, 20, 5, "row-0\r\nrow-1\r\nrow-2\r\nrow-3\r\nrow-4\r\nrow-5\r\nrow-6")
	var view View
	replica.Window(&view, 0, 5)
	view.Cursor = vtstate.CursorState{Column: 2, Row: 1, Visible: true, Shape: vtstate.CursorBlock}
	view.CursorLine = view.Lines[1].ID
	gtx := testContext()
	p.Layout(gtx, &view)

	prev := runDirtySteps(t, &p, gtx, &view, []dirtyStep{
		{"cursor col", func() { view.Cursor.Column = 4 }, 4, 1, map[int]bool{1: true}},
		{"cursor row", func() { view.Cursor.Row = 3; view.CursorLine = view.Lines[3].ID }, 3, 2, map[int]bool{1: true, 3: true}},
		{"cursor shape", func() { view.Cursor.Shape = vtstate.CursorUnderline }, 4, 1, map[int]bool{3: true}},
		{"cursor hide", func() { view.Cursor.Visible = false }, 4, 1, map[int]bool{3: true}},
		{"selection add", func() {
			view.HasSelection = true
			view.Selection = Extent{Start: Point{Line: view.Lines[2].ID, Column: 1}, End: Point{Line: view.Lines[2].ID, Column: 4}}
		}, 4, 1, map[int]bool{2: true}},
		{"selection extend", func() {
			view.Selection = Extent{Start: Point{Line: view.Lines[2].ID, Column: 1}, End: Point{Line: view.Lines[3].ID, Column: 3}}
		}, 3, 2, map[int]bool{2: true, 3: true}},
		{"selection clear", func() { view.HasSelection = false }, 3, 2, map[int]bool{2: true, 3: true}},
	})

	replica.Window(&view, 1, 5)
	view.Cursor.Visible = false
	gtx.Reset()
	p.Layout(gtx, &view)
	checkFrameHits(t, "scroll down 1 row", p.stats, 4, 1)
	checkCallIdentity(t, "scroll reuse", prev[1:5], captureRowCalls(&p, gtx, &view)[:4])

	runDirtySteps(t, &p, gtx, &view, []dirtyStep{
		{"scrollback boundary", func() { view.First = 1 }, 4, 1, map[int]bool{0: true}},
	})
	checkContentAndConfigInvalidation(t, &p, gtx, &view)
}

func checkContentAndConfigInvalidation(t *testing.T, p *Painter, gtx layout.Context, view *View) {
	t.Helper()
	runDirtySteps(t, p, gtx, view, []dirtyStep{
		{"content text", func() { view.Lines[0].Cells[1].Text = "Z" }, 4, 1, map[int]bool{0: true}},
		{"content style", func() { view.Lines[4].Cells[2].Style.Attributes |= vtstate.AttrBold }, 4, 1, map[int]bool{4: true}},
		{"content link", func() { view.Lines[4].Cells[2].Link = &vtstate.Link{URI: "https://example.com"} }, 4, 1, map[int]bool{4: true}},
	})

	view.Columns = 24
	for i := range view.Lines {
		for len(view.Lines[i].Cells) < 24 {
			view.Lines[i].Cells = append(view.Lines[i].Cells, vtstate.Cell{Text: " ", Width: 1})
		}
	}
	checkFullMiss := func(name string, ctx layout.Context) {
		t.Helper()
		ctx.Reset()
		p.Layout(ctx, view)
		checkFrameHits(t, name, p.stats, 0, 5)
	}
	checkFullMiss("resize columns", gtx)
	p.Font.Weight = font.Bold
	checkFullMiss("font change", gtx)
	p.TextSize = 16
	checkFullMiss("text size change", gtx)
	gtx.Metric = unit.Metric{PxPerDp: 2, PxPerSp: 2}
	checkFullMiss("metric scale change", gtx)
	gtx.Locale = system.Locale{Language: "ko"}
	checkFullMiss("locale change", gtx)
	p.Palette.Foreground = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	checkFullMiss("palette foreground change", gtx)
}

func TestPainterRowCacheEvictsLeastRecentlyUsedEntries(t *testing.T) {
	p := testPainter()
	gtx := testContext()
	lines := make([]Line, maxCachedRows+20)
	for i := range lines {
		lines[i] = Line{ID: int64(i), Cells: []vtstate.Cell{{Text: "x", Width: 1}}}
	}
	view := View{Columns: 10, First: -1, Lines: lines}
	p.Layout(gtx, &view)
	if got := p.rowCache().len(); got != maxCachedRows || p.stats.evictions != 20 {
		t.Fatalf("cache len = %d evictions = %d, want %d and 20", got, p.stats.evictions, maxCachedRows)
	}

	recentView := View{Columns: 10, First: -1, Lines: lines[maxCachedRows:]}
	gtx.Reset()
	p.Layout(gtx, &recentView)
	if p.stats.hits != 20 || p.stats.misses != 0 {
		t.Fatalf("recent rows after eviction: stats = %+v, want 20 hits 0 misses", p.stats)
	}

	evictedView := View{Columns: 10, First: -1, Lines: lines[:5]}
	gtx.Reset()
	p.Layout(gtx, &evictedView)
	if p.stats.misses != 5 || p.stats.hits != 0 {
		t.Fatalf("oldest evicted rows: stats = %+v, want 0 hits 5 misses", p.stats)
	}
}

func TestPainterHandlesEmptyViewsBlankRowsAndCursorShapes(t *testing.T) {
	p := testPainter()
	gtx := testContext()
	if dims := p.Layout(gtx, &View{}); dims.Size != (image.Point{}) {
		t.Fatalf("empty view size = %v, want 0,0", dims.Size)
	}

	blank := View{
		Columns: 10,
		First:   -1,
		Lines:   []Line{{ID: 1, Cells: []vtstate.Cell{{Text: " ", Width: 1}, {Text: " ", Width: 1}}}},
	}
	gtx.Reset()
	p.Layout(gtx, &blank)
	if calls := captureRowCalls(&p, gtx, &blank); calls[0] != (op.CallOp{}) {
		t.Fatalf("blank row produced non-zero CallOp %+v", calls[0])
	}

	for _, shape := range []vtstate.CursorShape{vtstate.CursorBlock, vtstate.CursorUnderline, vtstate.CursorBar} {
		view := View{
			Columns:    10,
			First:      -1,
			CursorLine: 2,
			Cursor:     vtstate.CursorState{Column: 1, Row: 0, Visible: true, Shape: shape},
			Lines:      []Line{{ID: 2, Cells: []vtstate.Cell{{Text: "a", Width: 1}, {Text: "b", Width: 1}}}},
		}
		gtx.Reset()
		macro := op.Record(gtx.Ops)
		p.Layout(gtx, &view)
		if call := macro.Stop(); call == (op.CallOp{}) {
			t.Fatalf("shape %d produced empty macro", shape)
		}
		if p.stats.cursorRects != 1 {
			t.Fatalf("shape %d cursorRects = %d, want 1", shape, p.stats.cursorRects)
		}
	}
}
