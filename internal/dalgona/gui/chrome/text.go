//go:build gui

package chrome

import (
	"image"
	"image/color"
	"math"

	"gioui.org/f32"
	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type TextStyle struct {
	Face     giofont.Typeface
	Weight   theme.Weight
	Size     theme.Sp
	Leading  float32
	Tracking float32
	Color    color.NRGBA
	MaxLines int
	Align    text.Alignment
	Wrap     text.WrapPolicy
}

func TrackingFor(size theme.Sp) float32 {
	switch {
	case size >= theme.SizeTitle:
		return theme.TrackingDisplay
	case size >= theme.SizeHeading:
		return theme.TrackingTitle
	case size <= theme.SizeCaption:
		return theme.TrackingCaption
	default:
		return theme.TrackingBody
	}
}

func PaintText(gtx layout.Context, shaper *text.Shaper, st TextStyle, txt string) layout.Dimensions {
	face := giofont.Font{Typeface: st.Face, Weight: platform.FontWeight(st.Weight)}
	if st.Tracking == 0 || txt == "" {
		l := widget.Label{MaxLines: st.MaxLines, LineHeightScale: st.Leading, Alignment: st.Align, WrapPolicy: st.Wrap}
		return l.Layout(gtx, shaper, face, unit.Sp(st.Size), txt, Material(gtx, st.Color))
	}
	pxPerEm := fixed.I(gtx.Sp(unit.Sp(st.Size)))
	step := fixed.Int26_6(math.Round(float64(pxPerEm) * float64(st.Tracking)))
	if step == 0 {
		l := widget.Label{MaxLines: st.MaxLines, LineHeightScale: st.Leading, Alignment: st.Align, WrapPolicy: st.Wrap}
		return l.Layout(gtx, shaper, face, unit.Sp(st.Size), txt, Material(gtx, st.Color))
	}
	return paintTracked(gtx, shaper, trackedParams{style: st, face: face, pxPerEm: pxPerEm, step: step, text: txt})
}

func DrawText(gtx layout.Context, shaper *text.Shaper, st TextStyle, txt string) layout.Dimensions {
	call, dims := Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, txt)
	})
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return dims
}

type trackedParams struct {
	style   TextStyle
	face    giofont.Font
	pxPerEm fixed.Int26_6
	step    fixed.Int26_6
	text    string
}

type trackedMetrics struct {
	viewport image.Rectangle
	padding  image.Rectangle
	bounds   image.Rectangle
	baseline int
	first    bool
	lines    int
}

func paintTracked(gtx layout.Context, shaper *text.Shaper, p trackedParams) layout.Dimensions {
	cs := gtx.Constraints
	shaper.LayoutString(text.Parameters{
		Font:            p.face,
		PxPerEm:         p.pxPerEm,
		MaxLines:        p.style.MaxLines,
		Alignment:       p.style.Align,
		WrapPolicy:      p.style.Wrap,
		MaxWidth:        cs.Max.X,
		MinWidth:        cs.Min.X,
		Locale:          gtx.Locale,
		LineHeightScale: p.style.Leading,
	}, p.text)
	material := Material(gtx, p.style.Color)
	m := op.Record(gtx.Ops)
	semantic.LabelOp(p.text).Add(gtx.Ops)
	metrics := trackedMetrics{viewport: image.Rectangle{Max: cs.Max}}
	var buf [64]text.Glyph
	line := buf[:0]
	for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
		if len(line) > 0 && g.Y != line[0].Y {
			if !metrics.flush(gtx, shaper, material, p, line) {
				line = line[:0]
				break
			}
			line = line[:0]
		}
		line = append(line, g)
		if g.Flags&text.FlagLineBreak != 0 {
			if !metrics.flush(gtx, shaper, material, p, line) {
				line = line[:0]
				break
			}
			line = line[:0]
		}
	}
	if len(line) > 0 {
		metrics.flush(gtx, shaper, material, p, line)
	}
	call := m.Stop()
	dims := layout.Dimensions{Size: cs.Constrain(metrics.bounds.Size())}
	dims.Baseline = dims.Size.Y - metrics.baseline
	vp := image.Rectangle{Min: metrics.padding.Min, Max: dims.Size.Add(metrics.padding.Max)}
	defer clip.Rect(vp).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return dims
}

func (m *trackedMetrics) flush(gtx layout.Context, shaper *text.Shaper, material op.CallOp, p trackedParams, line []text.Glyph) bool {
	if p.style.MaxLines > 0 && m.lines >= p.style.MaxLines {
		return false
	}
	m.lines++
	applyLineTracking(line, p.step, p.style.Align)
	visible := m.measureLine(line)
	if visible {
		drawGlyphRun(gtx, shaper, material, m.viewport.Min, line)
	}
	return p.style.MaxLines == 0 || m.lines < p.style.MaxLines
}

func applyLineTracking(line []text.Glyph, step fixed.Int26_6, align text.Alignment) {
	if len(line) <= 1 {
		return
	}
	shift := shiftLineClusters(line, step)
	alignTrackedLine(line, shift, align)
}

func shiftLineClusters(line []text.Glyph, step fixed.Int26_6) fixed.Int26_6 {
	var shift fixed.Int26_6
	last := len(line) - 1
	for i := range line {
		line[i].X += shift
		if i < last && line[i].Flags&text.FlagClusterBreak != 0 && line[i+1].Flags&text.FlagParagraphBreak == 0 {
			shift += clusterStep(line[i].Flags, step)
		}
	}
	return shift
}

func clusterStep(flags text.Flags, step fixed.Int26_6) fixed.Int26_6 {
	if flags&text.FlagTowardOrigin != 0 {
		return -step
	}
	return step
}

func alignTrackedLine(line []text.Glyph, shift fixed.Int26_6, align text.Alignment) {
	if shift == 0 {
		return
	}
	var offset fixed.Int26_6
	switch align {
	case text.End:
		offset = -shift
	case text.Middle:
		offset = -shift / 2
	case text.Start:
		return
	}
	for i := range line {
		line[i].X += offset
	}
}

func (m *trackedMetrics) measureLine(line []text.Glyph) bool {
	visible := false
	for _, g := range line {
		m.expandPadding(g)
		box := image.Rectangle{
			Min: image.Pt(g.X.Floor(), int(g.Y)-g.Ascent.Ceil()),
			Max: image.Pt((g.X + g.Advance).Ceil(), int(g.Y)+g.Descent.Ceil()),
		}
		if !m.first {
			m.first = true
			m.baseline = int(g.Y)
			m.bounds = box
		}
		if m.inViewport(box) {
			visible = true
			m.bounds = m.bounds.Union(box)
		}
	}
	return visible
}

func (m *trackedMetrics) expandPadding(g text.Glyph) {
	m.padding.Min.X = min(m.padding.Min.X, g.Bounds.Min.X.Floor())
	m.padding.Max.X = max(m.padding.Max.X, (g.Bounds.Max.X - g.Advance).Ceil())
	m.padding.Min.Y = min(m.padding.Min.Y, (g.Bounds.Min.Y + g.Ascent).Floor())
	m.padding.Max.Y = max(m.padding.Max.Y, (g.Bounds.Max.Y - g.Descent).Ceil())
}

func (m *trackedMetrics) inViewport(box image.Rectangle) bool {
	return box.Max.Y >= m.viewport.Min.Y && box.Min.Y <= m.viewport.Max.Y &&
		box.Max.X >= m.viewport.Min.X && box.Min.X <= m.viewport.Max.X
}

func drawGlyphRun(gtx layout.Context, shaper *text.Shaper, material op.CallOp, origin image.Point, line []text.Glyph) {
	at := f32.Pt(float32(line[0].X)/64, float32(line[0].Y)).Sub(layout.FPt(origin))
	t := op.Affine(f32.AffineId().Offset(at)).Push(gtx.Ops)
	path := shaper.Shape(line)
	outline := clip.Outline{Path: path}.Op().Push(gtx.Ops)
	material.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	outline.Pop()
	if call := shaper.Bitmaps(line); call != (op.CallOp{}) {
		call.Add(gtx.Ops)
	}
	t.Pop()
}
