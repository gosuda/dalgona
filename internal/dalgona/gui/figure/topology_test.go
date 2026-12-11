//go:build gui

package figure

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func sampleTopologyTheme() Theme {
	return Theme{
		Canvas:  Color{R: 0x10, G: 0x0F, B: 0x0F, A: 0xFF},
		Surface: Color{R: 0x1C, G: 0x1B, B: 0x1A, A: 0xFF},
		Tone:    Color{R: 0x28, G: 0x27, B: 0x26, A: 0xFF},
		Line:    Color{R: 0x34, G: 0x33, B: 0x31, A: 0xFF},
		Strong:  Color{R: 0x57, G: 0x56, B: 0x53, A: 0xFF},
		Text:    Color{R: 0xCE, G: 0xCD, B: 0xC3, A: 0xFF},
		Dim:     Color{R: 0x87, G: 0x85, B: 0x80, A: 0xFF},
		Accent:  Color{R: 0xDA, G: 0x70, B: 0x2C, A: 0xFF},
	}
}

func TestCompileTopologyD2AndViewerPanZoomWithZeroIdleFrames(t *testing.T) {
	res := rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 1,
		DoneCount:   1,
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", Role: "plan", State: "done", Model: "claude-sonnet-4"},
			{ID: "build", Label: "Builder", Role: "code", State: "working", Model: "gpt-5.4"},
		},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	}
	src := TopologyD2(res)
	if !strings.Contains(src, "plan -> build") {
		t.Fatalf("TopologyD2 = %q, want plan -> build edge", src)
	}
	list, err := CompileTopologyD2(t.Context(), src, sampleTopologyTheme())
	if err != nil {
		t.Fatalf("CompileTopologyD2: %v", err)
	}
	if list.Width <= 0 || list.Height <= 0 || len(list.Ops) == 0 {
		t.Fatalf("empty display list: %+v", list)
	}
	lines := TopologyTextLines(res)
	if len(lines) != 2 || !strings.Contains(lines[0], "Planner") {
		t.Fatalf("TopologyTextLines = %v", lines)
	}

	var viewer TopologyViewer
	router := new(input.Router)
	viewer.Set("k1", list, text.NewShaper(), Faces{})
	draw := func(now time.Time) (bool, image.Point) {
		ops := new(op.Ops)
		gtx := layout.Context{
			Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(640, 320)), Source: router.Source(),
		}
		dims := viewer.Layout(gtx, color.NRGBA{A: 0xFF}, color.NRGBA{R: 0x44, G: 0x44, B: 0x44, A: 0xFF})
		router.Frame(ops)
		_, woke := router.WakeupTime()
		return woke, dims.Size
	}
	checkTopologyViewerPanZoom(t, &viewer, router, draw)
}

func checkTopologyViewerPanZoom(t *testing.T, viewer *TopologyViewer, router *input.Router, draw func(time.Time) (bool, image.Point)) {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	if woke, size := draw(now); woke || size != image.Pt(640, 320) {
		t.Fatalf("initial viewer frame woke=%v size=%v, want false and 640x320", woke, size)
	}
	initialPan, initialZoom := viewer.Pan(), viewer.Zoom()
	viewer.ZoomIn()
	if viewer.Zoom() <= initialZoom {
		t.Fatalf("ZoomIn did not increase zoom: %v -> %v", initialZoom, viewer.Zoom())
	}
	router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(100, 100)},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(150, 130)},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(150, 130)},
	)
	if woke, _ := draw(now.Add(16 * time.Millisecond)); woke {
		t.Fatal("drag frame requested idle wakeup")
	}
	if viewer.Pan() == initialPan {
		t.Fatalf("drag did not change pan: stayed at %v", initialPan)
	}
	for i := range 3 {
		if woke, _ := draw(now.Add(time.Duration(i+2) * 16 * time.Millisecond)); woke {
			t.Fatalf("idle frame %d requested unexpected wakeup", i)
		}
	}
	viewer.ResetView()
	draw(now.Add(100 * time.Millisecond))
	if viewer.Zoom() != initialZoom {
		t.Fatalf("ResetView zoom = %v, want %v", viewer.Zoom(), initialZoom)
	}
}

func TestTopologyViewerBorderScalesWithDp(t *testing.T) {
	for _, scale := range []float32{1, 2, 3} {
		gtx := layout.Context{Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}}
		if got := borderWidth(gtx); got != scale {
			t.Fatalf("borderWidth(PxPerDp=%v) = %v, want %v", scale, got, scale)
		}
	}
	var viewer TopologyViewer
	router := new(input.Router)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops: ops, Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
		Constraints: layout.Exact(image.Pt(320, 180)), Source: router.Source(),
	}
	dims := viewer.Layout(gtx, color.NRGBA{A: 0xFF}, color.NRGBA{R: 0x44, G: 0x44, B: 0x44, A: 0xFF})
	if dims.Size != image.Pt(320, 180) {
		t.Fatalf("Layout size = %v, want 320x180", dims.Size)
	}
}
