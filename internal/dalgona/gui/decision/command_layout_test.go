//go:build gui

package decision

import (
	"bytes"
	"image"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestApprovalCommandWrapsRegularBodyCodeAtWordsAndSlashes(t *testing.T) {
	t.Setenv("EGL_PLATFORM", "surfaceless")
	h := newHarness(t)
	ps := paints{shaper: h.shaper, palette: theme.Night.Palette()}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(500, 300)}}
	style := chrome.TextStyle{Face: platform.CodeFace, Weight: 400, Size: theme.SizeBody, Leading: theme.LeadingCode, Color: ps.palette.Text}
	_, line := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, h.shaper, style, "0123456789")
	})
	left := int(theme.Space1 + theme.Space5)
	gtx.Constraints.Max.X = left + line.Size.X + int(theme.Space5)
	size := h.dock.commandBlock(ps, "install folder/filename", "")(gtx).Size
	got := commandPixels(t, gtx, size)
	gtx.Reset()
	chrome.FillRect(gtx, ps.palette.Tone, image.Rectangle{Max: size})
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, h.shaper, style, "install\nfolder/\nfilename")
	})
	chrome.Place(gtx, image.Pt(left, (size.Y-dims.Size.Y)/2), call)
	want := commandPixels(t, gtx, size)
	for y := range size.Y {
		start, end := got.PixOffset(int(theme.Space1), y), got.PixOffset(size.X, y)
		if !bytes.Equal(got.Pix[start:end], want.Pix[start:end]) {
			t.Fatalf("command differs from three regular body-size code lines at pixel row %d", y)
		}
	}
}

func commandPixels(t *testing.T, gtx layout.Context, size image.Point) *image.RGBA {
	t.Helper()
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return img
}

func TestLongCommandKeepsActionsVisibleAndScrollsToWorkspace(t *testing.T) {
	for name, command := range map[string]string{
		"300 characters": strings.Repeat("make test ", 30),
		"40 lines":       strings.Repeat(`make test\n`, 39) + "make build",
	} {
		t.Run(name, func(t *testing.T) { checkCommandLayout(t, command) })
	}
}

func checkCommandLayout(t *testing.T, command string) {
	h := newHarness(t)
	h.still = true
	window := image.Rect(0, 0, 900, 600)
	origin := image.Pt(384, 240)
	h.size = window.Max.Sub(origin).Sub(image.Pt(24, 0))
	params := `{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"` + command + `","cwd":"/work/repo"}`
	sc := sceneWith(thread(request("r1", methodCommand, 1, params)))
	h.frame(sc)
	dims := h.frame(sc)
	body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	for _, label := range []string{"Accept", "Decline"} {
		b := h.must(label, semantic.Button).Desc.Bounds
		if b.Empty() || !b.In(image.Rectangle{Max: dims.Size}) || !b.Add(origin).In(window) || b.Min.Y < body.Max.Y {
			t.Fatalf("%s bounds %v outside dock %v or overlapping details %v", label, b, dims.Size, body)
		}
	}
	full := strings.ReplaceAll(command, `\n`, "\n")
	text := h.must(full, semantic.Unknown).Desc.Bounds
	workspace := h.must("/work/repo", semantic.Unknown).Desc.Bounds
	if height := workspace.Min.Y - text.Min.Y; height > 40*int(theme.SizeBody)*2 {
		t.Errorf("command height %d exceeds 40 body rows with double spacing", height)
	}
	h.scrollToWorkspace(sc, body)
}

func (h *harness) scrollToWorkspace(sc scene, body image.Rectangle) {
	h.press(key.NamePageDown)
	h.frame(sc)
	if h.dock.details.Position.Offset <= 0 && h.dock.details.Position.First == 0 {
		h.t.Fatal("Page Down did not advance the details")
	}
	for range 40 {
		y := h.must("/work/repo", semantic.Unknown).Desc.Bounds.Min.Y
		if y >= body.Min.Y && y+int(theme.TargetMin) <= body.Max.Y {
			return
		}
		h.press(key.NameDownArrow)
		h.frame(sc)
	}
	h.t.Fatalf("keyboard scrolling never revealed workspace after command in %v", body)
}
