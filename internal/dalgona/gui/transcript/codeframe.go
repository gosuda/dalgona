//go:build gui

package transcript

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	copiedConfirmDuration = 1500 * time.Millisecond
	codeHBarTrackHeight   = theme.Dp(10)
	codeHBarRestHeight    = theme.Space1
	codeHBarActiveHeight  = theme.Dp(6)
	codeHBarPad           = theme.Dp(2)
	codeHBarMinThumb      = theme.Space7
)

type cardSegmentEdges struct {
	first bool
	last  bool
}

func paintCardSegment(gtx layout.Context, name theme.Name, bounds image.Rectangle, radius int, edges cardSegmentEdges) {
	if bounds.Empty() {
		return
	}
	if edges.first && edges.last {
		chrome.PaintCard(gtx, name, bounds, radius)
		return
	}
	border := chrome.Dp(gtx, theme.BorderWidth)
	clipRect := image.Rect(bounds.Min.X-border, bounds.Min.Y, bounds.Max.X+border, bounds.Max.Y)
	if !edges.last {
		clipRect.Max.Y++
	}
	card := bounds
	if !edges.first {
		card.Min.Y -= radius + border
	}
	if !edges.last {
		card.Max.Y += radius + border
	}
	defer clip.Rect(clipRect).Push(gtx.Ops).Pop()
	chrome.PaintCard(gtx, name, card, radius)
}

func (r *row) codeState(block int) *codeButtons {
	buttons := r.sourceActions.code[block]
	if buttons == nil {
		if r.sourceActions.code == nil {
			r.sourceActions.code = make(map[int]*codeButtons)
		}
		buttons = new(codeButtons)
		r.sourceActions.code[block] = buttons
	}
	return buttons
}

func (cb *codeButtons) extend(before, after document.Block) {
	if before.Kind != document.KindCode || after.Kind != document.KindCode || cb.fingerprint != before.Fingerprint {
		return
	}
	if cb.widest >= len(before.Rows) || cb.widest >= len(after.Rows) {
		return
	}
	a, b := before.Rows[cb.widest], after.Rows[cb.widest]
	if strings.HasPrefix(after.Projection.Text[b.Start:b.End], before.Projection.Text[a.Start:a.End]) {
		cb.fingerprint = after.Fingerprint
	}
}

func (cb *codeButtons) scrollLimit() float32 { return max(cb.maxWidth-float32(cb.viewWidth), 0) }

func (cb *codeButtons) scrollHorizontal(dx float32) bool {
	maxScroll := cb.scrollLimit()
	if maxScroll <= 0 {
		return false
	}
	next := min(max(cb.scrollX+dx, 0), maxScroll)
	if next == cb.scrollX {
		return false
	}
	cb.scrollX = next
	return true
}

func (cb *codeButtons) ensureVisible(x float32) {
	maxScroll := cb.scrollLimit()
	if maxScroll <= 0 || cb.viewWidth <= 0 {
		return
	}
	view := float32(cb.viewWidth)
	switch {
	case x < cb.scrollX:
		cb.scrollX = max(x, 0)
	case x > cb.scrollX+view:
		cb.scrollX = min(x-view, maxScroll)
	}
}

func (p *pane) revealCodeX(i int, x float32) {
	ref := p.vp.Row(i)
	r := p.order[ref.Entry]
	if ref.Block < 0 || ref.Block >= r.doc.Len() || r.doc.Block(ref.Block).Kind != document.KindCode {
		return
	}
	if cb := r.sourceActions.code[ref.Block]; cb != nil {
		cb.ensureVisible(x)
	}
}

func (cb *codeButtons) clampScroll() int {
	maxScroll := cb.scrollLimit()
	cb.scrollX = min(max(cb.scrollX, 0), maxScroll)
	return int(math.Round(float64(cb.scrollX)))
}

func (cb *codeButtons) copiedActive(gtx layout.Context) bool {
	if cb.copiedUntil.IsZero() {
		return false
	}
	if !gtx.Now.Before(cb.copiedUntil) {
		cb.copiedUntil = time.Time{}
		return false
	}
	gtx.Execute(op.InvalidateCmd{At: cb.copiedUntil})
	return true
}

func (t *Transcript) paintCodeRow(f *frame, info *placed, b document.Block, line int) {
	gtx, r, ref := f.gtx, f.row, f.ref
	buttons := r.codeState(ref.Block)
	edges := cardSegmentEdges{
		first: ref.Row == 0,
		last:  ref.Row == len(b.Rows)-1 || ref.Hidden > 0,
	}
	padX := chrome.Dp(gtx, theme.Space3)
	padY := chrome.Dp(gtx, theme.Space2)
	codeWidth := max(f.column-2*padX, 1)
	buttons.viewWidth = codeWidth
	if buttons.fingerprint != b.Fingerprint || buttons.metric != gtx.Metric || buttons.hidden != ref.Hidden {
		buttons.fingerprint, buttons.metric, buttons.hidden = b.Fingerprint, gtx.Metric, ref.Hidden
		t.remeasureCodeWidth(f, b, buttons)
	}
	startY := f.y
	macro := op.Record(gtx.Ops)
	if edges.first {
		t.layoutCodeHeader(f, b, buttons)
		f.y += padY
	}
	rl, at, scrollX := t.paintCodeLine(f, b, line, buttons, image.Pt(padX, codeWidth))
	t.foldNoteInset(f, padX)
	if edges.last {
		t.layoutCodeHScrollBar(f, buttons, padX, codeWidth)
		f.y += padY
	}
	call := macro.Stop()
	bounds := image.Rect(0, startY, f.column, f.y)
	paintCardSegment(gtx, f.env.Theme, bounds, chrome.Dp(gtx, theme.RadiusCard), edges)
	call.Add(gtx.Ops)
	info.layout = rl
	info.text = at
	info.code = buttons
	info.scrollX = scrollX
	info.clipWidth = codeWidth
}

func (t *Transcript) remeasureCodeWidth(f *frame, b document.Block, buttons *codeButtons) {
	widest := buttons.widest
	measured := buttons.maxWidth > 0
	buttons.maxWidth, buttons.widest = 0, 0
	if !measured || f.ref.Hidden > 0 || widest == f.ref.Row || widest >= len(b.Rows) {
		return
	}
	probe := *f
	probe.ref.Row = widest
	role := f.row.role(f.row.lineOf(b, widest))
	line := t.shape(textContext(f.gtx, buttons.viewWidth), &probe, b, role)
	buttons.maxWidth, buttons.widest = line.Width, widest
}

func (t *Transcript) paintCodeLine(f *frame, b document.Block, line int, buttons *codeButtons, geom image.Point) (*document.RowLayout, image.Point, int) {
	padX, codeWidth := geom.X, geom.Y
	gtx, r, ref := f.gtx, f.row, f.ref
	role := r.role(line)
	at := image.Pt(padX, f.y)
	cgtx := textContext(gtx, codeWidth)
	rl := t.shape(cgtx, f, b, role)
	if rl.Width > buttons.maxWidth {
		buttons.maxWidth, buttons.widest = rl.Width, ref.Row
	}
	scrollX := buttons.clampScroll()
	stack := op.Offset(at).Push(gtx.Ops)
	area := clip.Rect{Max: image.Pt(codeWidth, rl.Size().Y)}.Push(gtx.Ops)
	span := b.Rows[ref.Row]
	semantic.LabelOp(strings.TrimRight(b.Projection.Text[span.Start:span.End], "\n")).Add(gtx.Ops)
	t.rowSemantics(gtx, r, line, role)
	scrollShift := op.Offset(image.Pt(-scrollX, 0)).Push(gtx.Ops)
	ink := roleColor(t.palette, role)
	rl.SetTokens(t.codeTokens(f, b))
	rl.Paint(cgtx, f.env.Shaper, documentPalette(t.palette, ink), f.pane.selectedSpan(r, ref.Block, span))
	t.paintFormulas(cgtx, b, rl, ink)
	t.underline(gtx, r, b, ref.Row, rl)
	scrollShift.Pop()
	area.Pop()
	stack.Pop()
	f.y += rl.Size().Y
	return rl, at, scrollX
}

type codeHeaderState struct {
	language  string
	buttons   *codeButtons
	fold      rowAction
	hasFold   bool
	copyLabel string
	copyInk   color.NRGBA
}

func (t *Transcript) layoutCodeHeader(f *frame, b document.Block, buttons *codeButtons) {
	r := f.row
	f.addFocus(&buttons.copy)
	f.addFocus(&buttons.save)
	fold, hasFold := r.foldAction(f.ref, f.pane.scope)
	if hasFold {
		f.addFocus(fold.click)
	}
	f.stack(func(gtx layout.Context) layout.Dimensions {
		if buttons.copy.Clicked(gtx) {
			if t.copyCode(gtx, r, f.ref.Block, b) {
				buttons.copiedUntil = gtx.Now.Add(copiedConfirmDuration)
			}
		}
		if buttons.save.Clicked(gtx) {
			t.saveCode(r, f.ref.Block, b)
		}
		if hasFold && fold.click.Clicked(gtx) {
			fold.act(f)
		}
		st := codeHeaderState{
			language:  b.Language,
			buttons:   buttons,
			fold:      fold,
			hasFold:   hasFold,
			copyLabel: "Copy",
		}
		if buttons.copiedActive(gtx) {
			st.copyLabel, st.copyInk = "Copied", t.palette.AddedText
		}
		return t.paintCodeHeaderStrip(gtx, f, st)
	})
}

func (t *Transcript) paintCodeHeaderStrip(gtx layout.Context, f *frame, st codeHeaderState) layout.Dimensions {
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		inset := layout.Inset{Top: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space1), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space2)}
		return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, t.codeHeaderChildren(f, st)...)
		})
	})
	size := image.Pt(f.column, dims.Size.Y)
	t.paintCodeHeaderBackground(gtx, size)
	call.Add(gtx.Ops)
	return layout.Dimensions{Size: size}
}

func (t *Transcript) codeHeaderChildren(f *frame, st codeHeaderState) []layout.FlexChild {
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if st.language == "" {
				return layout.Dimensions{}
			}
			ts := chrome.TextStyle{
				Face: platform.CodeFace, Weight: theme.WeightTitle, Size: theme.SizeCaption,
				Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: t.palette.Dim, MaxLines: 1,
			}
			return chrome.DrawText(gtx, f.env.Shaper, ts, st.language)
		}),
	}
	if st.hasFold {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{click: st.fold.click, label: st.fold.name})
		}))
	}
	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click: &st.buttons.copy, label: st.copyLabel, tooltip: "Copy code", tip: &st.buttons.copyTip,
				ink: st.copyInk, above: true, alignRight: true,
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click: &st.buttons.save, label: "Save", tooltip: "Save source", tip: &st.buttons.saveTip,
				above: true, alignRight: true,
			})
		}),
	)
	return children
}

func (t *Transcript) paintCodeHeaderBackground(gtx layout.Context, size image.Point) {
	border := chrome.Dp(gtx, theme.BorderWidth)
	radius := chrome.Dp(gtx, theme.RadiusCard)
	inner := image.Rect(border, border, max(size.X-border, border), size.Y)
	if !inner.Empty() {
		topClip := clip.Rect(inner).Push(gtx.Ops)
		rrect := clip.UniformRRect(image.Rect(border, border, max(size.X-border, border), size.Y+radius), max(0, radius-border)).Push(gtx.Ops)
		chrome.FillRect(gtx, t.palette.Tone, inner)
		rrect.Pop()
		topClip.Pop()
	}
	if size.Y > border && size.X > 2*border {
		off := op.Offset(image.Pt(border, 0)).Push(gtx.Ops)
		chrome.Rule(gtx, t.palette.Line, size.X-2*border, size.Y-border)
		off.Pop()
	}
}

func (t *Transcript) foldNoteInset(f *frame, padX int) {
	if f.ref.Hidden <= 0 {
		return
	}
	f.stack(func(gtx layout.Context) layout.Dimensions {
		left := unit.Dp(float32(padX) / max(gtx.Metric.PxPerDp, 1))
		return layout.Inset{Left: left, Top: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.Dim), "… "+countLabel(f.ref.Hidden, "more line", "more lines")+" folded")
		})
	})
}

type hScrollSpan struct {
	start float32
	end   float32
}

func (t *Transcript) layoutCodeHScrollBar(f *frame, buttons *codeButtons, padX, codeWidth int) {
	maxW := buttons.maxWidth
	if maxW <= float32(codeWidth)+1 || codeWidth <= 0 {
		return
	}
	span := hScrollSpan{
		start: min(max(buttons.scrollX/maxW, 0), 1),
		end:   min(max((buttons.scrollX+float32(codeWidth))/maxW, 0), 1),
	}
	if span.end-span.start >= 1 {
		return
	}
	f.stack(func(gtx layout.Context) layout.Dimensions {
		trackH := chrome.Dp(gtx, codeHBarTrackHeight)
		trackSize := image.Pt(codeWidth, trackH)
		barGtx := gtx
		barGtx.Constraints = layout.Exact(trackSize)
		off := op.Offset(image.Pt(padX, 0)).Push(gtx.Ops)
		buttons.hbar.Update(barGtx, layout.Horizontal, span.start, span.end)
		paintCodeHScrollTrack(barGtx, t.palette, buttons, trackSize, span)
		off.Pop()
		if delta := buttons.hbar.ScrollDistance(); delta != 0 && buttons.scrollHorizontal(delta*maxW) {
			gtx.Execute(op.InvalidateCmd{})
		}
		return layout.Dimensions{Size: image.Pt(f.column, trackH)}
	})
}

func paintCodeHScrollTrack(gtx layout.Context, p theme.Palette, buttons *codeButtons, size image.Point, span hScrollSpan) {
	area := image.Rectangle{Max: size}
	defer clip.Rect(area).Push(gtx.Ops).Pop()
	chrome.Cursor(gtx, area, pointer.CursorPointer)
	buttons.hbar.AddDrag(gtx.Ops)
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	track := clip.Rect(area).Push(gtx.Ops)
	buttons.hbar.AddTrack(gtx.Ops)
	track.Pop()
	pad := chrome.Dp(gtx, codeHBarPad)
	trackLen := max(0, size.X-2*pad)
	if trackLen <= 0 {
		return
	}
	viewStart := int(math.Round(float64(span.start) * float64(trackLen)))
	viewEnd := int(math.Round(float64(span.end) * float64(trackLen)))
	thumbLen := min(trackLen, max(viewEnd-viewStart, chrome.Dp(gtx, codeHBarMinThumb)))
	thumbLeft := min(max(viewStart, 0), max(0, trackLen-thumbLen))
	active := buttons.hbar.Dragging() || buttons.hbar.IndicatorHovered() || buttons.hbar.TrackHovered()
	thumbH := chrome.Dp(gtx, codeHBarRestHeight)
	thumbColor := p.Line
	if active {
		thumbH = chrome.Dp(gtx, codeHBarActiveHeight)
		thumbColor = p.Strong
	}
	thumbY := max(0, size.Y-pad-thumbH)
	rect := image.Rect(pad+thumbLeft, thumbY, pad+thumbLeft+thumbLen, thumbY+thumbH)
	chrome.FillRRect(gtx, thumbColor, rect, max(1, thumbH/2))
	ind := clip.Rect(rect).Push(gtx.Ops)
	buttons.hbar.AddIndicator(gtx.Ops)
	ind.Pop()
}
