//go:build gui

package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/io/input"
	"gioui.org/io/semantic"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestWindowTextFitsAndContrasts(t *testing.T) {
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("DALGONA_GUI_RENDER_DIR")
	if dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for name, palette := range map[string]theme.Name{"light": theme.Day, "dark": theme.Night} {
		for _, size := range []image.Point{image.Pt(1280, 800), image.Pt(900, 600)} {
			captureWindowSize(t, assets, dir, name, guitest.Scene{Size: size, Theme: palette, SidebarWidth: 360})
		}
	}
}

func captureWindowSize(t *testing.T, assets guitest.Assets, dir, name string, base guitest.Scene) {
	for _, sample := range []galleryScene{
		{name: "empty"},
		{name: "thread"},
		{name: "approval", decision: true},
		{name: "settings", panel: "settings", panelLabel: "Verbosity"},
		{name: "preset", panel: "preset", panelLabel: "Smol"},
	} {
		t.Run(fmt.Sprintf("%s-%s-%dx%d", sample.name, name, base.Size.X, base.Size.Y), func(t *testing.T) {
			sc := base
			sc.Empty = sample.name == "empty"
			sc.Setup = func(f *guitest.Fixture) error {
				return windowData(f, sample.name)
			}
			if !sc.Empty && !sample.decision {
				sc.Draft = galleryDraft
			}
			rig := galleryWindow(t, assets, sc)
			if err := sample.drive(rig); err != nil {
				t.Fatal(err)
			}
			if sc.Empty && (!rig.HasLabel("No threads yet") || !rig.HasLabel("Select a thread in the list to continue.")) {
				t.Fatal("connected empty window did not show both the empty lane and the connected workspace prompt")
			}
			checkWindowContrast(t, sc.Theme.Palette())
			checkWindowRuns(t, assets, rig)
			capturePNG(t, rig, dir, filepath.Base(t.Name())+".png")
		})
	}
}

func windowData(f *guitest.Fixture, name string) error {
	if name == "empty" {
		return nil
	}
	f.Threads = f.Threads[:1]
	f.Threads[0].UpdatedAt = 0
	f.Threads[0].Name = "Ink"
	if name == "approval" {
		return waitingThread(f)
	}
	if name != "thread" {
		return nil
	}
	item, err := f.Item("frame-answer", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: "## Offscreen chrome verification\n\nThe frame uses the selected palette.\n\n```go\nink := palette.Text\n```\n\n```diff\n-ink := palette.Dim\n+ink := palette.Text\n```\n"})
	if err != nil {
		return err
	}
	items := f.Turns[0].Items
	items[len(items)-1] = item
	return nil
}

func nonTextNode(node input.SemanticNode) bool {
	d := node.Desc
	return d.Class != semantic.Unknown || d.Label == "" || len(node.Children) != 0 || d.Bounds.Dy() <= 1 || d.Bounds.Dx() == d.Bounds.Dy()
}

func checkWindowRuns(t *testing.T, assets guitest.Assets, rig *guitest.Rig) {
	var measure op.Ops
	gtx := layout.Context{Ops: &measure, Metric: rig.Metric, Locale: system.Locale{Language: "en"}}
	style := chrome.TextStyle{Face: platform.ProseFace, Size: theme.SizeCaption, Weight: theme.WeightText, Leading: theme.LeadingTight}
	measured := 0
	for _, node := range rig.Nodes {
		d := node.Desc
		if nonTextNode(node) {
			continue
		}
		measured++
		measure.Reset()
		gtx.Constraints.Max = image.Pt(1<<16, 1<<16)
		dims := chrome.PaintText(gtx, assets.Shaper, style, d.Label)
		if dims.Size.X <= d.Bounds.Dx() {
			continue
		}
		gtx.Constraints.Max.X = d.Bounds.Dx()
		wrapped := chrome.PaintText(gtx, assets.Shaper, style, d.Label)
		if wrapped.Size.Y > d.Bounds.Dy() {
			t.Errorf("%q needs %dpx in %dpx, wrapped height %d exceeds %d", d.Label, dims.Size.X, d.Bounds.Dx(), wrapped.Size.Y, d.Bounds.Dy())
		}
	}
	if measured == 0 {
		t.Fatal("no text bounds exposed")
	}
}

func checkWindowContrast(t *testing.T, p theme.Palette) {
	for _, fg := range []color.NRGBA{p.Text, p.Dim, p.AccentText, p.FailedText, p.AddedText, p.WarningText} {
		for _, bg := range []color.NRGBA{p.Canvas, p.Surface, p.Tone} {
			a, b := windowLuminance(fg), windowLuminance(bg)
			if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 4.5 {
				t.Errorf("%v on %v contrast %.2f below 4.5:1", fg, bg, ratio)
			}
		}
	}
}

func windowLuminance(c color.NRGBA) float64 {
	linear := func(channel uint8) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}
