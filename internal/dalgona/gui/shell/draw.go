//go:build gui

package shell

import (
	"image"
	"image/color"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func logical(v theme.Dp) unit.Dp {
	return unit.Dp(v)
}

func font(face giofont.Typeface, weight theme.Weight) giofont.Font {
	return giofont.Font{Typeface: face, Weight: platform.FontWeight(weight)}
}

func labelled(gtx layout.Context, label string, w layout.Widget) layout.Dimensions {
	call, dims := chrome.Record(gtx, w)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(label).Add(gtx.Ops)
	call.Add(gtx.Ops)
	return dims
}

func landmark(gtx layout.Context, label string, ground color.NRGBA, w layout.Widget) layout.Dimensions {
	call, dims := chrome.Record(gtx, w)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	if label != "" {
		semantic.LabelOp(label).Add(gtx.Ops)
	}
	if ground.A > 0 {
		paint.FillShape(gtx.Ops, ground, clip.Rect{Max: dims.Size}.Op())
	}
	call.Add(gtx.Ops)
	return dims
}

func drainPointerGuard(gtx layout.Context, target event.Tag, box image.Rectangle) {
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: target, Kinds: pointer.Press | pointer.Release}); !ok {
			break
		}
	}
	stack := clip.Rect(box).Push(gtx.Ops)
	event.Op(gtx.Ops, target)
	stack.Pop()
}
