//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestTwoLineTooltipLeavesBodyLeadingBetweenBaselines(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	r.size = image.Pt(160, 96)
	p := theme.Night.Palette()
	height := func(text string) int {
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(r.size)}
		FillRect(gtx, p.Canvas, image.Rectangle{Max: r.size})
		tip := Tooltip{visible: true, text: text}
		tip.Paint(gtx, TooltipSpec{Shaper: r.shaper, Palette: p}, image.Point{})
		img := renderHeadless(t, r.size, ops)
		for y := r.size.Y - 1; y >= 0; y-- {
			if img.RGBAAt(16, y) != img.RGBAAt(16, r.size.Y-1) {
				return y
			}
		}
		t.Fatal("tooltip not painted")
		return 0
	}
	if step := height("Permission\nPermission") - height("Permission"); step < int(float32(theme.SizeCaption)*theme.LeadingBody) {
		t.Errorf("tooltip baseline distance %d below body leading", step)
	}
}
