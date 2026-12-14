//go:build gui

package main

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

func TestWindowTextFitsAndContrasts(t *testing.T) {
	configureHeadlessEnv()
	assets, err := loadRenderAssets()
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
			captureWindowSize(t, assets, dir, name, renderScene{width: size.X, height: size.Y, theme: palette})
		}
	}
}

func captureWindowSize(t *testing.T, assets renderAssets, dir, name string, base renderScene) {
	for _, scene := range []renderScene{{name: "empty"}, {name: "thread"}, {name: "approval", decision: true}, {name: "settings", panel: "settings", panelLabel: "Verbosity"}, {name: "preset", panel: "preset", panelLabel: "Smol"}} {
		scene.width, scene.height, scene.theme = base.width, base.height, base.theme
		t.Run(fmt.Sprintf("%s-%s-%dx%d", scene.name, name, scene.width, scene.height), func(t *testing.T) {
			rig := windowFixture(t, assets, scene)
			defer rig.close()
			if scene.name == "empty" {
				rig.settleIdle()
			} else if err := rig.prepare(scene); err != nil {
				t.Fatal(err)
			}
			ops := rig.layoutFrame()
			checkWindowContrast(t, rig.theme.Palette())
			checkWindowRuns(t, assets, rig)
			img, err := captureHeadless(scene.width, scene.height, ops)
			if err != nil {
				t.Fatal(err)
			}
			if dir == "" {
				return
			}
			if err := writePNG(filepath.Join(dir, filepath.Base(t.Name())+".png"), img); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type windowPort struct{ *renderPort }

func (p windowPort) Call(ctx context.Context, link client.Link, method string, params, result any) error {
	switch method {
	case "dalgona/settings/read":
		return json.Unmarshal([]byte(`{"version":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","settings":[{"key":"approval","value":"ask","options":["auto","yolo","ask"]},{"key":"verbosity","value":"medium","options":["low","medium","high"]},{"key":"icons","value":"auto","options":["auto","unicode","nerd"]}]}`), result)
	case rpc.MethodDeciderList:
		return json.Unmarshal([]byte(`{"selected":"","resolved":"local/smol","candidates":[{"spec":"local/smol","label":"Smol","provider":"local","authenticated":true}]}`), result)
	default:
		return p.renderPort.Call(ctx, link, method, params, result)
	}
}

func windowFixture(t *testing.T, assets renderAssets, sc renderScene) *renderRig {
	port, err := newRenderPort(sc.decision)
	if err != nil {
		t.Fatal(err)
	}
	port.threads = port.threads[:1]
	port.threads[0].UpdatedAt = 0
	port.threads[0].Name = "Ink"
	if sc.name == "empty" {
		port.threads = nil
	}
	if sc.name == "thread" {
		item, itemErr := port.makeItem("frame-answer", rpc.KindAgent, nil, renderField{name: "text", data: "## Offscreen chrome verification\n\nThe frame uses the selected palette.\n\n```go\nink := palette.Text\n```\n\n```diff\n-ink := palette.Dim\n+ink := palette.Text\n```\n"})
		if itemErr != nil {
			t.Fatal(itemErr)
		}
		items := port.turns[0].Items
		items[len(items)-1] = item
	}
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	stateDir := t.TempDir()
	owner := state.New(signal, stateDir)
	port.owner = owner
	dock, err := composer.New(composer.Host{Wake: signal})
	if err != nil {
		t.Fatal(err)
	}
	views := transcript.New(transcript.Deps{Math: assets.mathFont, MathText: assets.mathText, FigureText: assets.figureText, Wake: signal})
	panels := panel.New(nil, nil)
	frame := shell.New(shell.Config{Shaper: assets.shaper, Window: renderWindowID, Submit: owner.Submit, Wake: signal, SidebarWidth: 360, Parts: shell.Parts{Transcript: views, Composer: dock, Request: decision.NewDock(), Panels: renderPanelRoutes(panels), Settlers: []shell.Settler{panels}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if runErr := owner.Run(ctx, windowPort{port}); runErr != nil {
			t.Error(runErr)
		}
	}()
	return &renderRig{ctx: ctx, cancel: cancel, done: done, stateDir: stateDir, port: port, owner: owner, frame: frame, views: views, dock: dock, panels: panels, router: new(input.Router), wake: wake, now: time.Unix(renderBaseUnix, 0).UTC(), size: image.Pt(sc.width, sc.height), theme: sc.theme}
}

func nonTextNode(node input.SemanticNode) bool {
	d := node.Desc
	return d.Class != semantic.Unknown || d.Label == "" || len(node.Children) != 0 || d.Bounds.Dy() <= 1 || d.Bounds.Dx() == d.Bounds.Dy()
}

func checkWindowRuns(t *testing.T, assets renderAssets, rig *renderRig) {
	var measure op.Ops
	gtx := layout.Context{Ops: &measure, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	style := chrome.TextStyle{Face: platform.ProseFace, Size: theme.SizeCaption, Weight: theme.WeightText, Leading: theme.LeadingTight}
	measured := 0
	for _, node := range rig.nodes {
		d := node.Desc
		if nonTextNode(node) {
			continue
		}
		measured++
		measure.Reset()
		gtx.Constraints.Max = image.Pt(1<<16, 1<<16)
		dims := chrome.PaintText(gtx, assets.shaper, style, d.Label)
		if dims.Size.X <= d.Bounds.Dx() {
			continue
		}
		gtx.Constraints.Max.X = d.Bounds.Dx()
		wrapped := chrome.PaintText(gtx, assets.shaper, style, d.Label)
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
