//go:build gui

package terminal

import (
	"image"
	"image/color"
	"strings"
	"unicode/utf8"
	"weak"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

type Painter struct {
	Shaper   *text.Shaper
	Palette  Palette
	Font     font.Font
	TextSize unit.Sp
	cache    *rowCache
	stats    paintStats
}

type paintStats struct {
	hits        int
	misses      int
	evictions   int
	bgRects     int
	glyphRuns   int
	decorRects  int
	cursorRects int
}

type cellMetrics struct {
	size     image.Point
	baseline int
}

type rowInput struct {
	line      Line
	cursor    rowCursor
	selection rowSelection
	boundary  bool
	columns   int
}

type frameSpec struct {
	cache   *rowCache
	style   rowStyleKey
	metrics cellMetrics
}

type bgRun struct {
	start int
	end   int
	color color.NRGBA
}

type glyphStyle struct {
	fg     color.NRGBA
	bold   bool
	italic bool
}

type glyphRun struct {
	start int
	end   int
	style glyphStyle
}

type underlineKind uint8

const (
	underlineNone underlineKind = iota
	underlineSingle
	underlineDouble
)

type decorRun struct {
	start  int
	end    int
	double bool
	color  color.NRGBA
}

type runCell struct {
	col     int
	runeEnd int
	visible bool
}

type glyphPlaceState struct {
	cellIdx       int
	runePos       int
	cellOriginX   fixed.Int26_6
	cellOriginSet bool
}

func (p *Painter) rowCache() *rowCache {
	if p.cache != nil && (p.Shaper == nil || p.cache.shaper == weak.Make(p.Shaper)) {
		return p.cache
	}
	p.cache = cacheForShaper(p.Shaper)
	return p.cache
}

func (p *Painter) computeMetrics(gtx layout.Context) cellMetrics {
	p.Shaper.LayoutString(p.params(gtx, p.Font), "M")
	var m cellMetrics
	for g, ok := p.Shaper.NextGlyph(); ok; g, ok = p.Shaper.NextGlyph() {
		m = cellMetrics{
			size:     image.Pt(max(g.Advance.Ceil(), 1), max((g.Ascent+g.Descent).Ceil(), 1)),
			baseline: g.Ascent.Ceil(),
		}
	}
	if m.size == (image.Point{}) {
		size := max(gtx.Sp(p.TextSize), 2)
		m = cellMetrics{size: image.Pt(size/2, size), baseline: size}
	}
	return m
}

func (p *Painter) params(gtx layout.Context, f font.Font) text.Parameters {
	return text.Parameters{
		Font:     f,
		PxPerEm:  fixed.I(gtx.Sp(p.TextSize)),
		MaxLines: 1,
		MaxWidth: 1 << 24,
		Locale:   gtx.Locale,
	}
}

func (p *Painter) styleKey(gtx layout.Context, columns int) rowStyleKey {
	return rowStyleKey{
		palette:  p.Palette,
		font:     p.Font,
		textSize: p.TextSize,
		pxPerDp:  gtx.Metric.PxPerDp,
		pxPerSp:  gtx.Metric.PxPerSp,
		locale:   gtx.Locale,
		columns:  columns,
	}
}

func (p *Painter) Layout(gtx layout.Context, v *View) layout.Dimensions {
	cache := p.rowCache()
	m := cache.metricsFor(p, gtx)
	size := image.Pt(m.size.X*v.Columns, m.size.Y*len(v.Lines))
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, p.Palette.Background, clip.Rect{Max: size}.Op())
	frame := frameSpec{cache: cache, style: p.styleKey(gtx, v.Columns), metrics: m}
	var stats paintStats
	for row, line := range v.Lines {
		input := rowInput{
			line:      line,
			cursor:    rowCursorFor(v, line.ID),
			selection: rowSelectionFor(v, line),
			boundary:  line.ID == v.First,
			columns:   v.Columns,
		}
		if call := p.renderRow(gtx, frame, input, &stats); call != (op.CallOp{}) {
			stack := op.Offset(image.Pt(0, row*m.size.Y)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			stack.Pop()
		}
	}
	p.stats = stats
	return layout.Dimensions{Size: size}
}

func (p *Painter) renderRow(gtx layout.Context, frame frameSpec, row rowInput, stats *paintStats) op.CallOp {
	key := rowCacheKey{lineID: row.line.ID, style: frame.style}
	spec := rowSpec{
		metrics:   frame.metrics,
		boundary:  row.boundary,
		cursor:    row.cursor,
		selection: row.selection,
		hash:      hashCells(row.line.Cells),
	}
	if call, ok := frame.cache.lookup(key, spec, row.line.Cells); ok {
		stats.hits++
		return call
	}
	stats.misses++
	call, rowStats := emitRowMacro(gtx, p, row, frame.metrics)
	stats.bgRects += rowStats.bgRects
	stats.cursorRects += rowStats.cursorRects
	stats.glyphRuns += rowStats.glyphRuns
	stats.decorRects += rowStats.decorRects
	stats.evictions += frame.cache.store(key, spec, row.line.Cells, call)
	return call
}

type rowEmitter struct {
	ops *op.Ops
	gtx layout.Context
	p   *Painter
	m   cellMetrics
}

func emitRowMacro(gtx layout.Context, p *Painter, row rowInput, m cellMetrics) (op.CallOp, paintStats) {
	var bgBuf [64]bgRun
	var glyphBuf [32]glyphRun
	var ulBuf, stBuf [32]decorRun
	bgs := appendBackgroundRuns(bgBuf[:0], &p.Palette, row.line, row.selection)
	glyphs := appendGlyphRuns(glyphBuf[:0], &p.Palette, row.line, row.cursor)
	underlines := appendUnderlineRuns(ulBuf[:0], &p.Palette, row.line, row.cursor)
	strikes := appendStrikeRuns(stBuf[:0], &p.Palette, row.line, row.cursor)
	hasBoundary := row.boundary && row.columns > 0
	if len(bgs) == 0 && !row.cursor.visible && len(glyphs) == 0 && len(underlines) == 0 && len(strikes) == 0 && !hasBoundary {
		return op.CallOp{}, paintStats{}
	}
	macroOps := new(op.Ops)
	macro := op.Record(macroOps)
	em := rowEmitter{ops: macroOps, gtx: gtx, p: p, m: m}
	var stats paintStats
	stats.bgRects = emitBackgrounds(macroOps, bgs, m)
	stats.cursorRects = emitCursor(macroOps, gtx, &p.Palette, row.cursor, m)
	stats.glyphRuns = em.emitGlyphRuns(row.line, glyphs)
	stats.decorRects = emitDecorations(macroOps, gtx, underlines, strikes, m)
	if hasBoundary {
		paint.FillShape(macroOps, p.Palette.Boundary, clip.Rect{Max: image.Pt(row.columns*m.size.X, 1)}.Op())
	}
	return macro.Stop(), stats
}

func rowCursorFor(v *View, lineID int64) rowCursor {
	if !v.Cursor.Visible || lineID != v.CursorLine {
		return rowCursor{}
	}
	return rowCursor{visible: true, column: v.Cursor.Column, shape: v.Cursor.Shape}
}

func rowSelectionFor(v *View, line Line) rowSelection {
	if !v.HasSelection || len(line.Cells) == 0 || line.ID < v.Selection.Start.Line || line.ID > v.Selection.End.Line {
		return rowSelection{}
	}
	start, end := selectionColumns(v.Selection, line.ID, len(line.Cells))
	if start > end {
		return rowSelection{}
	}
	return rowSelection{active: true, start: start, end: end}
}

func selectionColumns(e Extent, lineID int64, cols int) (start, end int) {
	if e.Rectangle {
		return max(0, e.Start.Column), min(cols-1, e.End.Column)
	}
	if lineID == e.Start.Line {
		start = max(0, e.Start.Column)
	}
	end = cols - 1
	if lineID == e.End.Line {
		end = min(cols-1, e.End.Column)
	}
	return start, end
}

func appendBackgroundRuns(dst []bgRun, p *Palette, line Line, sel rowSelection) []bgRun {
	for x := 0; x < len(line.Cells); {
		bg := cellBackground(p, line, sel, x)
		end := x + 1
		for end < len(line.Cells) && cellBackground(p, line, sel, end) == bg {
			end++
		}
		if bg != p.Background {
			dst = append(dst, bgRun{start: x, end: end, color: bg})
		}
		x = end
	}
	return dst
}

func cellBackground(p *Palette, line Line, sel rowSelection, x int) color.NRGBA {
	if sel.covers(x) {
		return p.Selection
	}
	style := line.Cells[baseCellIndex(line, x)].Style
	_, bg := p.colors(style)
	return bg
}

func emitBackgrounds(ops *op.Ops, runs []bgRun, m cellMetrics) int {
	for _, r := range runs {
		rect := image.Rect(r.start*m.size.X, 0, r.end*m.size.X, m.size.Y)
		paint.FillShape(ops, r.color, clip.Rect(rect).Op())
	}
	return len(runs)
}

func emitCursor(ops *op.Ops, gtx layout.Context, p *Palette, cursor rowCursor, m cellMetrics) int {
	if !cursor.visible {
		return 0
	}
	cell := image.Rect(cursor.column*m.size.X, 0, (cursor.column+1)*m.size.X, m.size.Y)
	thickness := max(gtx.Dp(unit.Dp(theme.TerminalCursorWidth)), 1)
	switch cursor.shape {
	case vtstate.CursorUnderline:
		cell.Min.Y = cell.Max.Y - thickness
	case vtstate.CursorBar:
		cell.Max.X = cell.Min.X + thickness
	case vtstate.CursorBlock:
	}
	paint.FillShape(ops, p.Cursor, clip.Rect(cell).Op())
	return 1
}

func isBlankCell(c vtstate.Cell) bool {
	return c.Continuation() || c.Text == " " || c.Text == ""
}

func baseCellIndex(line Line, x int) int {
	if line.Cells[x].Continuation() && x > 0 {
		return x - 1
	}
	return x
}

func cellForeground(p *Palette, line Line, cursor rowCursor, x int) color.NRGBA {
	fg, bg := p.colors(line.Cells[x].Style)
	if cursor.visible && cursor.shape == vtstate.CursorBlock && x == cursor.column {
		return bg
	}
	return fg
}

func cellGlyphStyle(p *Palette, line Line, cursor rowCursor, x int) glyphStyle {
	attr := line.Cells[x].Style.Attributes
	return glyphStyle{
		fg:     cellForeground(p, line, cursor, x),
		bold:   attr&vtstate.AttrBold != 0,
		italic: attr&vtstate.AttrItalic != 0,
	}
}

func appendGlyphRuns(dst []glyphRun, p *Palette, line Line, cursor rowCursor) []glyphRun {
	for x := 0; x < len(line.Cells); {
		if isBlankCell(line.Cells[x]) {
			x++
			continue
		}
		style := cellGlyphStyle(p, line, cursor, x)
		end := scanGlyphRunEnd(p, line, cursor, x, style)
		dst = append(dst, glyphRun{start: x, end: end, style: style})
		x = end
	}
	return dst
}

func scanGlyphRunEnd(p *Palette, line Line, cursor rowCursor, start int, style glyphStyle) int {
	end := start + 1
	for x := start + 1; x < len(line.Cells); x++ {
		if isBlankCell(line.Cells[x]) {
			continue
		}
		if cellGlyphStyle(p, line, cursor, x) != style {
			break
		}
		end = x + 1
	}
	return end
}

func (p *Painter) runFont(s glyphStyle) font.Font {
	f := p.Font
	if s.bold {
		f.Weight = font.Bold
	}
	if s.italic {
		f.Style = font.Italic
	}
	return f
}

func (e rowEmitter) emitGlyphRuns(line Line, runs []glyphRun) int {
	count := 0
	var glyphBuf [256]text.Glyph
	for _, r := range runs {
		glyphs, rtl := e.shapeGlyphRun(glyphBuf[:0], line, r)
		if rtl {
			count += e.emitCellByCellRun(line, r)
			continue
		}
		if paintShapedGlyphs(e.ops, e.p.Shaper, r.style.fg, glyphs, e.m.baseline) {
			count++
		}
	}
	return count
}

func (e rowEmitter) shapeGlyphRun(dst []text.Glyph, line Line, run glyphRun) ([]text.Glyph, bool) {
	var cellBuf [256]runCell
	textStr, cells := buildRunText(line.Cells, run.start, run.end, cellBuf[:0])
	if len(cells) == 0 {
		return dst, false
	}
	params := e.p.params(e.gtx, e.p.runFont(run.style))
	params.DisableSpaceTrim = true
	e.p.Shaper.LayoutString(params, textStr)
	return collectRunGlyphs(dst, e.p.Shaper, cells, e.m.size.X)
}

func buildRunText(cells []vtstate.Cell, start, end int, dst []runCell) (string, []runCell) {
	if end-start == 1 {
		txt := sanitizeCellText(cells[start].Text)
		dst = append(dst, runCell{col: start, runeEnd: utf8.RuneCountInString(txt), visible: txt != " "})
		return txt, dst
	}
	var b strings.Builder
	b.Grow(end - start)
	runeCount := 0
	for x := start; x < end; x++ {
		c := cells[x]
		if c.Continuation() {
			continue
		}
		txt := sanitizeCellText(c.Text)
		runeCount += utf8.RuneCountInString(txt)
		dst = append(dst, runCell{col: x, runeEnd: runeCount, visible: txt != " "})
		b.WriteString(txt)
	}
	return b.String(), dst
}

func sanitizeCellText(s string) string {
	if s == "" || s == "\n" || s == "\r" {
		return " "
	}
	if strings.ContainsAny(s, "\r\n") {
		return strings.Map(replaceNewline, s)
	}
	return s
}

func replaceNewline(r rune) rune {
	if r == '\r' || r == '\n' {
		return ' '
	}
	return r
}

func collectRunGlyphs(dst []text.Glyph, shaper *text.Shaper, cells []runCell, cellW int) ([]text.Glyph, bool) {
	var clusterBuf [16]text.Glyph
	cluster := clusterBuf[:0]
	var st glyphPlaceState
	for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
		if g.Flags&text.FlagTowardOrigin != 0 {
			return dst, true
		}
		cluster = append(cluster, g)
		if g.Flags&text.FlagClusterBreak == 0 {
			continue
		}
		dst = placeCluster(dst, cluster, cells, cellW, &st)
		st.runePos += int(g.Runes)
		cluster = cluster[:0]
	}
	return dst, false
}

func placeCluster(dst, cluster []text.Glyph, cells []runCell, cellW int, st *glyphPlaceState) []text.Glyph {
	for st.cellIdx < len(cells) && st.runePos >= cells[st.cellIdx].runeEnd {
		st.cellIdx++
		st.cellOriginSet = false
	}
	if st.cellIdx >= len(cells) || !cells[st.cellIdx].visible {
		return dst
	}
	if !st.cellOriginSet {
		st.cellOriginX = minClusterX(cluster)
		st.cellOriginSet = true
	}
	baseX := fixed.I(cells[st.cellIdx].col * cellW)
	for _, g := range cluster {
		g.X = baseX + (g.X - st.cellOriginX)
		dst = append(dst, g)
	}
	return dst
}

func minClusterX(cluster []text.Glyph) fixed.Int26_6 {
	origin := cluster[0].X
	for _, g := range cluster[1:] {
		origin = min(origin, g.X)
	}
	return origin
}

func (e rowEmitter) emitCellByCellRun(line Line, run glyphRun) int {
	params := e.p.params(e.gtx, e.p.runFont(run.style))
	count := 0
	var buf [8]text.Glyph
	for x := run.start; x < run.end; x++ {
		c := line.Cells[x]
		if isBlankCell(c) {
			continue
		}
		e.p.Shaper.LayoutString(params, sanitizeCellText(c.Text))
		glyphs := drainGlyphs(buf[:0], e.p.Shaper)
		if len(glyphs) == 0 {
			continue
		}
		placeCellGlyphs(glyphs, x*e.m.size.X)
		if paintShapedGlyphs(e.ops, e.p.Shaper, run.style.fg, glyphs, e.m.baseline) {
			count++
		}
	}
	return count
}

func drainGlyphs(dst []text.Glyph, shaper *text.Shaper) []text.Glyph {
	for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
		dst = append(dst, g)
	}
	return dst
}

func placeCellGlyphs(glyphs []text.Glyph, x int) {
	firstX := glyphs[0].X
	baseX := fixed.I(x)
	for i := range glyphs {
		glyphs[i].X = baseX + (glyphs[i].X - firstX)
	}
}

func paintShapedGlyphs(ops *op.Ops, shaper *text.Shaper, fg color.NRGBA, glyphs []text.Glyph, baseline int) bool {
	if len(glyphs) == 0 {
		return false
	}
	offset := f32.Pt(float32(glyphs[0].X)/64, float32(baseline))
	stack := op.Affine(f32.AffineId().Offset(offset)).Push(ops)
	outline := clip.Outline{Path: shaper.Shape(glyphs)}.Op().Push(ops)
	paint.ColorOp{Color: fg}.Add(ops)
	paint.PaintOp{}.Add(ops)
	outline.Pop()
	if call := shaper.Bitmaps(glyphs); call != (op.CallOp{}) {
		call.Add(ops)
	}
	stack.Pop()
	return true
}

func cellUnderline(p *Palette, line Line, cursor rowCursor, x int) (underlineKind, color.NRGBA) {
	bx := baseCellIndex(line, x)
	c := line.Cells[bx]
	if c.Style.Underline == vtstate.UnderlineNone && c.Link == nil {
		return underlineNone, color.NRGBA{}
	}
	fg := cellForeground(p, line, cursor, bx)
	ink := p.resolve(c.Style.UnderlineColor, fg)
	if c.Style.Underline == vtstate.UnderlineDouble {
		return underlineDouble, ink
	}
	return underlineSingle, ink
}

func cellStrike(p *Palette, line Line, cursor rowCursor, x int) (color.NRGBA, bool) {
	bx := baseCellIndex(line, x)
	c := line.Cells[bx]
	if c.Style.Attributes&vtstate.AttrStrikethrough == 0 {
		return color.NRGBA{}, false
	}
	return cellForeground(p, line, cursor, bx), true
}

func appendUnderlineRuns(dst []decorRun, p *Palette, line Line, cursor rowCursor) []decorRun {
	for x := 0; x < len(line.Cells); {
		kind, ink := cellUnderline(p, line, cursor, x)
		end := x + 1
		for end < len(line.Cells) {
			nextKind, nextInk := cellUnderline(p, line, cursor, end)
			if nextKind != kind || nextInk != ink {
				break
			}
			end++
		}
		if kind != underlineNone {
			dst = append(dst, decorRun{start: x, end: end, double: kind == underlineDouble, color: ink})
		}
		x = end
	}
	return dst
}

func appendStrikeRuns(dst []decorRun, p *Palette, line Line, cursor rowCursor) []decorRun {
	for x := 0; x < len(line.Cells); {
		ink, ok := cellStrike(p, line, cursor, x)
		end := x + 1
		for end < len(line.Cells) {
			nextInk, nextOK := cellStrike(p, line, cursor, end)
			if nextOK != ok || nextInk != ink {
				break
			}
			end++
		}
		if ok {
			dst = append(dst, decorRun{start: x, end: end, color: ink})
		}
		x = end
	}
	return dst
}

func emitDecorations(ops *op.Ops, gtx layout.Context, underlines, strikes []decorRun, m cellMetrics) int {
	lineH := max(gtx.Dp(unit.Dp(theme.BorderWidth)), 1)
	count := 0
	for _, r := range underlines {
		y := m.baseline + lineH
		paint.FillShape(ops, r.color, clip.Rect{Min: image.Pt(r.start*m.size.X, y), Max: image.Pt(r.end*m.size.X, y+lineH)}.Op())
		count++
		if r.double {
			y += 2 * lineH
			paint.FillShape(ops, r.color, clip.Rect{Min: image.Pt(r.start*m.size.X, y), Max: image.Pt(r.end*m.size.X, y+lineH)}.Op())
			count++
		}
	}
	yStrike := m.size.Y / 2
	for _, r := range strikes {
		paint.FillShape(ops, r.color, clip.Rect{Min: image.Pt(r.start*m.size.X, yStrike), Max: image.Pt(r.end*m.size.X, yStrike+lineH)}.Op())
		count++
	}
	return count
}
