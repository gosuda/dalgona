//go:build gui

package chrome

import (
	"fmt"
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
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

func TestPaintTextWrappedBaselineAdvance(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	for _, st := range []TextStyle{
		{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeCaption, Leading: theme.LeadingLabel},
		{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription},
		{Face: platform.ProseFace, Weight: theme.WeightTitle, Size: theme.SizeLabel, Leading: theme.LeadingOption},
		{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeLabel, Leading: theme.LeadingLabel},
		{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading, Leading: theme.LeadingQuestion},
		{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle, Leading: theme.LeadingCardTitle},
	} {
		st.Color = theme.Night.Palette().Text
		for _, scale := range []float32{1, 1.5, 2} {
			for _, tracking := range []float32{0, TrackingFor(st.Size)} {
				st.Tracking = tracking
				name := fmt.Sprintf("%gsp/leading=%g/%gx/tracking=%g", st.Size, st.Leading, scale, tracking)
				t.Run(name, func(t *testing.T) {
					checkWrappedAdvance(t, r, scale, st)
				})
			}
		}
	}
}

func checkWrappedAdvance(t *testing.T, r *testRig, scale float32, st TextStyle) {
	t.Helper()
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: scale}}
	em := gtx.Sp(unit.Sp(st.Size))
	column := image.Pt(3*em, 10*em)
	const breaks = "HH\nHH\nHH\nHH\nHH\nHH"
	cases := []struct {
		text         string
		width        int
		limit, lines int
		leading      float32
	}{
		{breaks, column.X, 1, 1, st.Leading},
		{breaks, column.X, 2, 2, st.Leading},
		{breaks, column.X, 0, 6, st.Leading},
		{breaks, column.X, 0, 6, theme.LeadingBody},
		{"HH HH HH HH", 5 * em / 2, 0, 4, st.Leading},
	}
	size := image.Pt(len(cases)*column.X, column.Y)
	FillRect(gtx, theme.Night.Palette().Canvas, image.Rectangle{Max: size})
	for i, tc := range cases {
		gtx.Constraints = layout.Constraints{Max: image.Pt(tc.width, column.Y)}
		st.MaxLines, st.Leading = tc.limit, tc.leading
		offset := op.Offset(image.Pt(i*column.X, 0)).Push(gtx.Ops)
		PaintText(gtx, r.shaper, st, tc.text)
		offset.Pop()
	}
	img := renderHeadless(t, size, gtx.Ops)
	for i, tc := range cases {
		rows := paintedLineTops(img, image.Rect(i*column.X, 0, (i+1)*column.X, column.Y))
		if len(rows) != tc.lines {
			t.Errorf("width=%d MaxLines=%d leading=%g: painted lines at %v, want %d", tc.width, tc.limit, tc.leading, rows, tc.lines)
			continue
		}
		minimum := max(1.4*float32(em), tc.leading*float32(em)-1)
		for j := 1; j < len(rows); j++ {
			if got := rows[j] - rows[j-1]; float32(got) < minimum {
				t.Errorf("width=%d MaxLines=%d leading=%g: lines %d–%d advanced %dpx, want at least %gpx", tc.width, tc.limit, tc.leading, j, j+1, got, minimum)
			}
		}
	}
}

func paintedLineTops(img *image.RGBA, bounds image.Rectangle) []int {
	background := img.RGBAAt(bounds.Max.X-1, bounds.Min.Y)
	var tops []int
	inLine := false
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		ink := false
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if img.RGBAAt(x, y) != background {
				ink = true
				break
			}
		}
		if ink && !inLine {
			tops = append(tops, y)
		}
		inLine = ink
	}
	return tops
}
