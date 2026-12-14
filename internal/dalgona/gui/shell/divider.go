//go:build gui

package shell

import (
	"image"
	"math"
	"strconv"

	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type dividerRange struct{ lower, upper, direction int }

func (r dividerRange) width(gtx layout.Context, tag *gesture.Drag, width int) int {
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: tag},
			key.Filter{Focus: tag, Name: key.NameLeftArrow, Optional: key.ModShift},
			key.Filter{Focus: tag, Name: key.NameRightArrow, Optional: key.ModShift},
			key.Filter{Focus: tag, Name: key.NameHome}, key.Filter{Focus: tag, Name: key.NameEnd})
		if !ok {
			return width
		}
		if k, pressed := ev.(key.Event); pressed && k.State == key.Press {
			width = min(r.upper, max(r.lower, r.step(k, width)))
		}
	}
}

func (r dividerRange) step(k key.Event, width int) int {
	if k.Name == key.NameHome {
		return r.lower
	}
	if k.Name == key.NameEnd {
		return r.upper
	}
	step := int(theme.Space2)
	if k.Modifiers.Contain(key.ModShift) {
		step = int(theme.Space8)
	}
	if k.Name == key.NameLeftArrow {
		step = -step
	}
	return width + r.direction*step
}

func (s *Shell) divider(gtx layout.Context, p theme.Palette, rect image.Rectangle, tag *gesture.Drag, name string) {
	s.focus.drawn(gtx, tag)
	if gtx.Focused(tag) {
		off := op.Offset(rect.Min).Push(gtx.Ops)
		chrome.FocusRing(gtx, p.Text, rect.Size(), 0)
		off.Pop()
	}
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	pointer.CursorColResize.Add(gtx.Ops)
	tag.Add(gtx.Ops)
	pixels := (rect.Min.X + rect.Max.X) / 2
	limit := s.sidebarLimit(gtx)
	if tag == &s.drawer.resize {
		pixels = gtx.Constraints.Max.X - pixels
		limit = s.drawer.maxW
	}
	width := int(math.Round(float64(pixels) / float64(max(gtx.Metric.PxPerDp, 0.01))))
	value := strconv.Itoa(width)
	n := platform.SemanticNode{Role: platform.RoleSeparator, Name: name, Value: value, Focusable: true, Description: value + " dp. Use Left or Right to resize, Shift for larger steps, Home or End for limits."}
	if width >= limit {
		n.Description += " At maximum width."
	}
	n.Add(gtx.Ops)
	access.Add(gtx, rect, n, access.Actions{Tag: tag})
}
