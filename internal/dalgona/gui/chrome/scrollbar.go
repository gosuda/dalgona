//go:build gui

package chrome

import (
	"image"
	"math"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	scrollbarTrackWidth     theme.Dp = 10
	scrollbarRestWidth      theme.Dp = 4
	scrollbarActiveWidth    theme.Dp = 6
	scrollbarMajorPad       theme.Dp = 2
	scrollbarMinorPad       theme.Dp = 2
	scrollbarMinThumbLength theme.Dp = 28
)

type Scrollbar struct {
	bar widget.Scrollbar
}

func (s *Scrollbar) Dragging() bool {
	return s.bar.Dragging()
}

func (s *Scrollbar) Hovered() bool {
	return s.bar.IndicatorHovered() || s.bar.TrackHovered()
}

func (s *Scrollbar) Layout(gtx layout.Context, p theme.Palette, start, end float32) (layout.Dimensions, float32) {
	start = clampFraction(start)
	end = max(start, clampFraction(end))
	if end-start >= 1 || gtx.Constraints.Max.Y <= 0 {
		return layout.Dimensions{}, 0
	}
	trackSize := image.Pt(Dp(gtx, scrollbarTrackWidth), gtx.Constraints.Max.Y)
	gtx.Constraints = layout.Exact(trackSize)
	s.bar.Update(gtx, layout.Vertical, start, end)
	s.paint(gtx, p, trackSize, start, end)
	return layout.Dimensions{Size: trackSize}, s.bar.ScrollDistance()
}

func (s *Scrollbar) LayoutList(gtx layout.Context, p theme.Palette, list *layout.List, count int, el layout.ListElement) layout.Dimensions {
	dims := list.Layout(gtx, count, el)
	if dims.Size.X <= 0 || dims.Size.Y <= 0 {
		return dims
	}
	start, end := listViewport(list.Position, count, dims.Size.Y)
	if end-start >= 1 {
		return dims
	}
	trackW := Dp(gtx, scrollbarTrackWidth)
	barGtx := gtx
	barGtx.Constraints = layout.Exact(image.Pt(trackW, dims.Size.Y))
	off := op.Offset(image.Pt(max(0, dims.Size.X-trackW), 0)).Push(gtx.Ops)
	_, delta := s.Layout(barGtx, p, start, end)
	off.Pop()
	if delta != 0 && count > 0 {
		list.ScrollBy(delta * float32(count))
		gtx.Execute(op.InvalidateCmd{})
	}
	return dims
}

func (s *Scrollbar) paint(gtx layout.Context, p theme.Palette, size image.Point, start, end float32) {
	area := image.Rectangle{Max: size}
	defer clip.Rect(area).Push(gtx.Ops).Pop()
	pointer.CursorPointer.Add(gtx.Ops)
	s.bar.AddDrag(gtx.Ops)
	s.paintTrackAndThumb(gtx, p, size, start, end)
}

func (s *Scrollbar) paintTrackAndThumb(gtx layout.Context, p theme.Palette, size image.Point, start, end float32) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	area := image.Rectangle{Max: size}
	track := clip.Rect(area).Push(gtx.Ops)
	s.bar.AddTrack(gtx.Ops)
	track.Pop()
	majorPad := Dp(gtx, scrollbarMajorPad)
	minorPad := Dp(gtx, scrollbarMinorPad)
	trackLen := max(0, size.Y-2*majorPad)
	if trackLen <= 0 {
		return
	}
	thumbTop, thumbLen := thumbGeometry(trackLen, start, end, Dp(gtx, scrollbarMinThumbLength))
	active := s.Dragging() || s.Hovered()
	thumbW := Dp(gtx, scrollbarRestWidth)
	thumbColor := p.Line
	if active {
		thumbW = Dp(gtx, scrollbarActiveWidth)
		thumbColor = p.Strong
	}
	thumbX := max(0, size.X-minorPad-thumbW)
	rect := image.Rect(thumbX, majorPad+thumbTop, thumbX+thumbW, majorPad+thumbTop+thumbLen)
	FillRRect(gtx, thumbColor, rect, max(1, thumbW/2))
	ind := clip.Rect(rect).Push(gtx.Ops)
	s.bar.AddIndicator(gtx.Ops)
	ind.Pop()
}

func thumbGeometry(trackLen int, start, end float32, minLen int) (top, length int) {
	viewStart := int(math.Round(float64(start) * float64(trackLen)))
	viewEnd := int(math.Round(float64(end) * float64(trackLen)))
	length = min(trackLen, max(viewEnd-viewStart, minLen))
	top = min(max(viewStart, 0), max(0, trackLen-length))
	return top, length
}

func listViewport(pos layout.Position, count, viewportPx int) (start, end float32) {
	if !listHasOverflow(pos, count, viewportPx) {
		return 0, 1
	}
	length := float32(pos.Length)
	elem := length / float32(count)
	vStart := clampFraction((float32(pos.First)*elem + float32(pos.Offset)) / length)
	vEnd := clampFraction((float32(pos.First+pos.Count)*elem + float32(pos.OffsetLast)) / length)
	return adjustViewport(vStart, vEnd, float32(viewportPx)/length)
}

func listHasOverflow(pos layout.Position, count, viewportPx int) bool {
	if count <= 0 || pos.Count <= 0 || pos.Length <= 0 || viewportPx <= 0 {
		return false
	}
	return pos.BeforeEnd || pos.First != 0 || pos.Offset > 0
}

func adjustViewport(vStart, vEnd, visFrac float32) (float32, float32) {
	vFrac := vEnd - vStart
	if vFrac >= 1 {
		return 0, 1
	}
	err := visFrac - vFrac
	adjStart := clampFraction(vStart - (vStart/(1-vFrac))*err)
	adjEnd := clampFraction(vEnd + ((1-vEnd)/(1-vFrac))*err)
	if adjEnd <= adjStart {
		return 0, 1
	}
	return adjStart, adjEnd
}

func clampFraction(v float32) float32 {
	return min(max(v, 0), 1)
}
