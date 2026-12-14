//go:build gui

package document

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	tableMeasureRows   = 24
	tableCellPadX      = unit.Dp(theme.Space3)
	tableCellPadY      = unit.Dp(6)
	tableMinColWidth   = unit.Dp(48)
	tableBorderDefault = unit.Dp(theme.BorderWidth)
)

type tableRowLayout struct {
	cols   []float32
	padX   float32
	padY   float32
	header bool
	last   bool
}

type tableCellRun struct {
	col      int
	clusters []int
}

func (r *RowLayout) TableColumns() []float32 {
	if r.table == nil {
		return nil
	}
	out := make([]float32, len(r.table.cols))
	copy(out, r.table.cols)
	return out
}

func MeasureTableColumns(gtx layout.Context, shaper *text.Shaper, b Block, t Typography) []float32 {
	inset := float32(len(b.Containers) * gtx.Dp(t.Indent))
	avail := max(float32(gtx.Constraints.Max.X)-inset, 1)
	return tableColumnEdges(gtx, shaper, b, t, avail)
}

func (r *RowLayout) shapeTableRow(gtx layout.Context, shaper *text.Shaper, t Typography, inset float32) *RowLayout {
	avail := max(r.width-inset, 1)
	padX := float32(gtx.Dp(tableCellPadX))
	padY := float32(gtx.Dp(tableCellPadY))
	cols := t.TableColumns
	if len(cols) < 2 {
		cols = tableColumnEdges(gtx, shaper, r.block, t, avail)
	}
	rowTypo := tableTypography(t, r.row == 0)
	span := r.block.Rows[r.row]
	var clusters []Cluster
	for _, s := range segments(r.block.Projection, span) {
		clusters = r.shapeSegment(gtx, shaper, rowTypo, s, clusters)
	}
	measure := Measure{
		MaxWidth:   avail,
		LineHeight: float32(gtx.Sp(t.sizeFor(r.block, 0))) * t.LineHeight,
		Inset:      inset,
		NoWrap:     true,
	}
	r.Flow = Arrange(r.block.Projection.Text, span, clusters, measure)
	r.alignTableCells(cols, padX, padY)
	r.table = &tableRowLayout{
		cols:   cols,
		padX:   padX,
		padY:   padY,
		header: r.row == 0,
		last:   r.row == len(r.block.Rows)-1,
	}
	r.width = max(r.width, cols[len(cols)-1]+inset)
	return r
}

func tableTypography(t Typography, header bool) Typography {
	if !header {
		return t
	}
	t.Body.Weight = t.Heading.Weight
	return t
}

func tableColumnEdges(gtx layout.Context, shaper *text.Shaper, b Block, t Typography, avail float32) []float32 {
	ncols := tableColumnCount(b)
	widths := make([]float32, ncols)
	padX := float32(gtx.Dp(tableCellPadX))
	minCol := float32(gtx.Dp(tableMinColWidth))
	limit := min(len(b.Rows), tableMeasureRows)
	for row := range limit {
		rowTypo := tableTypography(t, row == 0)
		measured := measureTableRowCells(gtx, shaper, b, row, rowTypo)
		for col, w := range measured {
			if col < ncols {
				widths[col] = max(widths[col], w+2*padX)
			}
		}
	}
	for col := range widths {
		widths[col] = max(widths[col], minCol)
	}
	fitTableColumns(widths, avail, minCol)
	edges := make([]float32, ncols+1)
	for col, w := range widths {
		edges[col+1] = edges[col] + w
	}
	return edges
}

func tableColumnCount(b Block) int {
	ncols := max(len(b.Alignments), 1)
	limit := min(len(b.Rows), tableMeasureRows)
	for row := range limit {
		span := b.Rows[row]
		tabs := 0
		for i := span.Start; i < span.End; i++ {
			if b.Projection.Text[i] == '\t' {
				tabs++
			}
		}
		ncols = max(ncols, tabs+1)
	}
	return ncols
}

func measureTableRowCells(gtx layout.Context, shaper *text.Shaper, b Block, row int, t Typography) []float32 {
	probe := &RowLayout{block: b, row: row}
	widths := make([]float32, 1, max(len(b.Alignments), 1))
	col := 0
	for _, s := range segments(b.Projection, b.Rows[row]) {
		if control(b.Projection.Text, s.text) {
			if b.Projection.Text[s.text.Start] == '\t' {
				col++
				widths = append(widths, 0)
			}
			continue
		}
		var clusters []Cluster
		clusters = probe.shapeSegment(gtx, shaper, t, s, clusters)
		for _, c := range clusters {
			widths[col] += c.Advance
		}
	}
	return widths
}

func fitTableColumns(widths []float32, avail, minCol float32) {
	total := sumFloat32(widths)
	if total <= avail || total <= 0 {
		return
	}
	if float32(len(widths))*minCol >= avail {
		each := avail / float32(len(widths))
		for i := range widths {
			widths[i] = each
		}
		return
	}
	scale := avail / total
	for i := range widths {
		widths[i] = max(widths[i]*scale, minCol)
	}
	excess := sumFloat32(widths) - avail
	if excess <= 0 {
		return
	}
	shrinkAboveMin(widths, minCol, excess)
}

func shrinkAboveMin(widths []float32, minCol, excess float32) {
	slack := float32(0)
	for _, w := range widths {
		slack += max(w-minCol, 0)
	}
	if slack <= 0 {
		return
	}
	for i := range widths {
		extra := max(widths[i]-minCol, 0)
		widths[i] -= excess * (extra / slack)
	}
}

func sumFloat32(values []float32) float32 {
	total := float32(0)
	for _, v := range values {
		total += v
	}
	return total
}

func (r *RowLayout) alignTableCells(cols []float32, padX, padY float32) {
	if len(r.Lines) == 0 {
		return
	}
	line := &r.Lines[0]
	line.Top = 0
	line.Baseline += padY
	line.Bottom += 2 * padY
	r.Height = line.Bottom
	ncols := len(cols) - 1
	r.Width = cols[ncols]
	line.Width = cols[ncols]
	r.placeTableOrder(cols, padX, line.Clusters)
}

func (r *RowLayout) placeTableOrder(cols []float32, padX float32, span Span) {
	order := r.Order[span.Start:span.End]
	col := 0
	prevEnd := cols[0] + padX
	for start := 0; start < len(order); {
		if r.tab(order[start]) {
			col, prevEnd = r.placeTableTab(order[start], cols, padX, col, prevEnd)
			start++
			continue
		}
		end := r.tableCellEnd(order, start)
		if end == start {
			r.X[order[start]] = prevEnd
			start++
			continue
		}
		prevEnd = r.alignCellSlice(order[start:end], cols[col], cols[col+1], padX, r.cellAlignment(col))
		r.syncPrevTabAdvance(order, start)
		start = end
	}
}

func (r *RowLayout) placeTableTab(tabIdx int, cols []float32, padX float32, col int, prevEnd float32) (int, float32) {
	r.X[tabIdx] = prevEnd
	if col+1 < len(cols)-1 {
		col++
	}
	nextStart := cols[col] + padX
	r.Clusters[tabIdx].Advance = max(nextStart-prevEnd, 0)
	return col, nextStart
}

func (r *RowLayout) tableCellEnd(order []int, start int) int {
	end := start
	for end < len(order) && !r.tab(order[end]) && !r.newline(order[end]) {
		end++
	}
	return end
}

func (r *RowLayout) syncPrevTabAdvance(order []int, start int) {
	if start > 0 && r.tab(order[start-1]) {
		tabIdx := order[start-1]
		r.Clusters[tabIdx].Advance = max(r.X[order[start]]-r.X[tabIdx], 0)
	}
}

func (r *RowLayout) cellAlignment(col int) Alignment {
	if col >= 0 && col < len(r.block.Alignments) {
		return r.block.Alignments[col]
	}
	return AlignNone
}

func (r *RowLayout) alignCellSlice(indices []int, left, right, padX float32, align Alignment) float32 {
	cellW := float32(0)
	for _, i := range indices {
		cellW += r.Clusters[i].Advance
	}
	inner := max(right-left-2*padX, 0)
	x := left + padX
	switch align {
	case AlignCenter:
		x += max((inner-cellW)/2, 0)
	case AlignRight:
		x += max(inner-cellW, 0)
	case AlignNone, AlignLeft:
	}
	for _, i := range indices {
		r.X[i] = x
		x += r.Clusters[i].Advance
	}
	return x
}

func (r *RowLayout) paintTable(gtx layout.Context, shaper *text.Shaper, p Palette, selected Span) {
	t := r.table
	w := t.cols[len(t.cols)-1]
	h := r.Height
	border := float32(max(gtx.Dp(tableBorderDefault), 1))
	r.paintTableSurface(gtx, p, w, h)
	for _, rect := range r.Highlight(selected) {
		fill(gtx, p.Selection, rect)
	}
	for _, line := range r.Lines {
		r.paintTableLine(gtx, shaper, p, line, border)
	}
	r.paintTableBorders(gtx, p, w, h, border)
}

func (r *RowLayout) paintTableSurface(gtx layout.Context, p Palette, w, h float32) {
	bg := p.TableSurface
	if r.table.header {
		bg = tableHeaderColor(p)
	}
	if bg.A > 0 {
		fill(gtx, bg, Rect{X0: 0, Y0: 0, X1: w, Y1: h})
	}
}

func tableHeaderColor(p Palette) color.NRGBA {
	if p.TableHeader.A > 0 {
		return p.TableHeader
	}
	return p.CodeBackground
}

func (r *RowLayout) paintTableBorders(gtx layout.Context, p Palette, w, h, border float32) {
	if r.table.header {
		fill(gtx, p.Rule, Rect{X0: 0, Y0: 0, X1: w, Y1: border})
	}
	fill(gtx, p.Rule, Rect{X0: 0, Y0: max(h-border, 0), X1: w, Y1: h})
	for i, x := range r.table.cols {
		x0 := x
		if i == len(r.table.cols)-1 {
			x0 = max(x-border, 0)
		}
		fill(gtx, p.Rule, Rect{X0: x0, Y0: 0, X1: x0 + border, Y1: h})
	}
}

func (r *RowLayout) paintTableLine(gtx layout.Context, shaper *text.Shaper, p Palette, line Line, border float32) {
	runs := r.tableCellRuns(line)
	cols := r.table.cols
	for _, run := range runs {
		if run.col+1 >= len(cols) || len(run.clusters) == 0 {
			continue
		}
		left := int(cols[run.col] + border)
		right := max(int(cols[run.col+1]-border), left)
		area := clip.Rect(image.Rect(left, 0, right, int(r.Height+0.5))).Push(gtx.Ops)
		r.paintTableCellClusters(gtx, shaper, p, line, run.clusters)
		area.Pop()
	}
}

func (r *RowLayout) tableCellRuns(line Line) []tableCellRun {
	order := r.Order[line.Clusters.Start:line.Clusters.End]
	ncols := len(r.table.cols) - 1
	var runs []tableCellRun
	col := 0
	for start := 0; start < len(order); {
		if r.tab(order[start]) {
			if col+1 < ncols {
				col++
			}
			start++
			continue
		}
		end := start
		for end < len(order) && !r.tab(order[end]) && !r.newline(order[end]) {
			end++
		}
		if end > start {
			runs = append(runs, tableCellRun{col: col, clusters: order[start:end]})
			start = end
		} else {
			start++
		}
	}
	return runs
}

func (r *RowLayout) paintTableCellClusters(gtx layout.Context, shaper *text.Shaper, p Palette, line Line, clusters []int) {
	for start := 0; start < len(clusters); {
		style := r.Clusters[clusters[start]].Style
		end := start + 1
		for end < len(clusters) && r.Clusters[clusters[end]].Style == style {
			end++
		}
		r.paintPiece(gtx, shaper, p, line, clusters[start:end])
		start = end
	}
}
