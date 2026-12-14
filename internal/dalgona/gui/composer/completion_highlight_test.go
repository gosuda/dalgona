//go:build gui

package composer

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestModelChoiceMarksOnlyVisibleMatch(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Models: []rpc.Model{{ID: "other", DisplayName: "\x1b[31mred xyzabcd"}}}}
	c := &completion{}
	rows := completionRows(c.appendModelCompletionItems(nil, h.env, mentionSpec{modelsOnly: true, modelQuery: "x"}))
	if len(rows) != 1 {
		t.Fatalf("expected one visible match, got %v", rows)
	}
	row := rows[0]
	var got string
	for field, text := range []string{row.primary, rowDescription(row)} {
		for part, marked := range row.match.Runs(field, text, 0) {
			if marked {
				part = "[" + part + "]"
			}
			got += part
		}
	}
	if got != "otherred [x]yzabcd" {
		t.Errorf("expected only visible x marked, got %q", got)
	}
}

func TestChoiceRowsUnderlineSeparatedMatches(t *testing.T) {
	t.Setenv("EGL_PLATFORM", "surfaceless")
	h := idleHarness(t, Host{})
	h.typeText("/mdl")
	h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Models: []rpc.Model{{ID: "a_b_c"}, {ID: "other", DisplayName: "한글あ"}}}}
	c := &completion{}
	rows := h.dock.paletteRows(h.env)
	for _, query := range []string{"abc", "한あ"} {
		items := c.appendModelCompletionItems(nil, h.env, mentionSpec{modelsOnly: true, modelQuery: query})
		rows = append(rows, completionRows(items)...)
	}
	rows = append(rows, completionRows(appendFileCompletionItems(nil, []string{"src/c_m_p_l.go"}, mentionSpec{fileQuery: "cmpl"}, 1))...)
	want := []int{3, 3, 2, 4}
	if len(rows) != len(want) {
		t.Fatalf("expected command, two models and file, got %v", rows)
	}
	for i, row := range rows {
		if got := accentRuns(t, h, row); got != want[i] {
			t.Errorf("%s: got %d accent runs, want %d", row.primary, got, want[i])
		}
	}
}

func accentRuns(t *testing.T, h *harness, row listRow) int {
	t.Helper()
	size := image.Pt(500, 60)
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	look := dockLook{shaper: h.env.Shaper, palette: h.env.Theme.Palette()}
	look.palette.AccentText = color.NRGBA{R: 255, A: 255}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: size}}
	list := choiceList{clicks: make([]widget.Clickable, 1)}
	list.row(gtx, look, row, 0)
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	runs, last := 0, -2
	for x := range size.X {
		for y := range size.Y {
			if img.RGBAAt(x, y) == (color.RGBA{R: 255, A: 255}) {
				if x > last+1 {
					runs++
				}
				last = x
				break
			}
		}
	}
	return runs
}
