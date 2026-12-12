//go:build gui

package figure

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	topologyMinZoom  float32 = 0.25
	topologyMaxZoom  float32 = 4.0
	topologyZoomStep float32 = 1.25
)

type TopologyViewer struct {
	canvas     *Canvas
	key        string
	pan        f32.Point
	zoom       float32
	fitPending bool
	drag       gesture.Drag
	scrollTag  int
	dragging   bool
	lastDrag   f32.Point
}

func (v *TopologyViewer) Set(key string, list *List, shaper *text.Shaper, faces Faces) {
	if list == nil {
		v.canvas, v.key = nil, ""
		return
	}
	if v.canvas != nil && v.key == key && v.canvas.List == list {
		return
	}
	v.canvas = NewCanvas(list, shaper, faces)
	v.key = key
	v.pan = f32.Point{}
	v.zoom = 1
	v.fitPending = true
}

func (v *TopologyViewer) Ready() bool { return v.canvas != nil }

func (v *TopologyViewer) Zoom() float32 {
	if v.zoom <= 0 {
		return 1
	}
	return v.zoom
}

func (v *TopologyViewer) Pan() f32.Point { return v.pan }

func (v *TopologyViewer) ZoomIn() {
	v.fitPending = false
	v.zoom = clampTopologyZoom(v.Zoom() * topologyZoomStep)
}

func (v *TopologyViewer) ZoomOut() {
	v.fitPending = false
	v.zoom = clampTopologyZoom(v.Zoom() / topologyZoomStep)
}

func (v *TopologyViewer) ResetView() {
	v.pan = f32.Point{}
	v.zoom = 1
	v.fitPending = true
}

func clampTopologyZoom(z float32) float32 {
	return min(max(z, topologyMinZoom), topologyMaxZoom)
}

func (v *TopologyViewer) Layout(gtx layout.Context, bg, border color.NRGBA) layout.Dimensions {
	size := gtx.Constraints.Max
	if size.X <= 0 || size.Y <= 0 {
		return layout.Dimensions{}
	}
	v.updateInput(gtx)
	if v.canvas != nil && v.fitPending {
		v.fitToViewport(gtx, size)
	}
	box := image.Rectangle{Max: size}
	area := clip.Rect(box).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, bg, clip.Rect(box).Op())
	event.Op(gtx.Ops, &v.scrollTag)
	v.drag.Add(gtx.Ops)
	if v.canvas != nil {
		v.canvas.Zoom = v.Zoom()
		offset := op.Affine(f32.Affine2D{}.Offset(v.pan)).Push(gtx.Ops)
		v.canvas.Layout(gtx)
		offset.Pop()
	}
	paintBorder(gtx, border, box)
	area.Pop()
	return layout.Dimensions{Size: size}
}

func (v *TopologyViewer) fitToViewport(gtx layout.Context, size image.Point) {
	v.fitPending = false
	w := v.canvas.List.Width * gtx.Metric.PxPerDp
	h := v.canvas.List.Height * gtx.Metric.PxPerDp
	if w <= 0 || h <= 0 {
		v.zoom, v.pan = 1, f32.Point{}
		return
	}
	scale := min(float32(size.X)/w, float32(size.Y)/h)
	v.zoom = clampTopologyZoom(min(1, scale*0.92))
	drawnW, drawnH := w*v.zoom, h*v.zoom
	v.pan = f32.Pt((float32(size.X)-drawnW)/2, (float32(size.Y)-drawnH)/2)
}

func (v *TopologyViewer) updateInput(gtx layout.Context) {
	for {
		ev, ok := v.drag.Update(gtx.Metric, gtx.Source, gesture.Both)
		if !ok {
			break
		}
		v.handleDrag(ev)
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &v.scrollTag,
			Kinds:   pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -1000, Max: 1000},
		})
		if !ok {
			break
		}
		if pe, isPtr := ev.(pointer.Event); isPtr && pe.Scroll.Y != 0 {
			if pe.Scroll.Y < 0 {
				v.ZoomIn()
			} else {
				v.ZoomOut()
			}
		}
	}
}

func (v *TopologyViewer) handleDrag(ev pointer.Event) {
	switch ev.Kind {
	case pointer.Press:
		v.dragging = true
		v.lastDrag = ev.Position
	case pointer.Drag:
		if v.dragging {
			v.fitPending = false
			v.pan = v.pan.Add(ev.Position.Sub(v.lastDrag))
		}
		v.lastDrag = ev.Position
	case pointer.Release, pointer.Cancel:
		v.dragging = false
	case pointer.Enter, pointer.Leave, pointer.Move, pointer.Scroll:
	}
}

func borderWidth(gtx layout.Context) float32 {
	if w := chrome.Dp(gtx, theme.BorderWidth); w > 0 {
		return float32(w)
	}
	return 1
}

func paintBorder(gtx layout.Context, col color.NRGBA, box image.Rectangle) {
	if col.A == 0 {
		return
	}
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: clip.Rect(box).Path(), Width: borderWidth(gtx)}.Op())
}
