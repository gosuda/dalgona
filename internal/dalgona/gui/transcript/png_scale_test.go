//go:build gui

package transcript

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"gioui.org/io/semantic"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestPNGScalesOfferTheDisplayDensityAsTheDefault(t *testing.T) {
	for _, tc := range []struct {
		density float32
		options []string
		def     int
		scale   float32
	}{
		{density: 1, options: []string{"1× (this display)", "2×", "3×", "4×"}, def: 0, scale: 1},
		{density: 1.5, options: []string{"1×", "1.5× (this display)", "2×", "3×", "4×"}, def: 1, scale: 1.5},
		{density: 2, options: []string{"1×", "2× (this display)", "3×", "4×"}, def: 1, scale: 2},
		{density: 0.75, options: []string{"1× (this display)", "2×", "3×", "4×"}, def: 0, scale: 1},
	} {
		choice, scales := pngScales(tc.density)
		if choice.Label != "Scale" || !slices.Equal(choice.Options, tc.options) || choice.Default != tc.def || scales[choice.Default] != tc.scale || len(scales) != len(tc.options) {
			t.Errorf("density %v: choice %+v, scales %v; want options %q with default %d at scale %v", tc.density, choice, scales, tc.options, tc.def, tc.scale)
		}
	}
}

type scaleSaves struct {
	mu       sync.Mutex
	requests []platform.DialogRequest
	pick     int
	dest     string
}

func (s *scaleSaves) save(_ context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	return platform.DialogResult{Files: []string{s.dest}, Choice: s.pick}, nil
}

func (s *scaleSaves) last(t *testing.T) platform.DialogRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		t.Fatal("Save PNG opened no save dialog")
	}
	return s.requests[len(s.requests)-1]
}

func (h *harness) buttonLabels() []string {
	var out []string
	for _, n := range h.nodes {
		if n.Desc.Class == semantic.Button {
			out = append(out, n.Desc.Label)
		}
	}
	return out
}

func savedWidth(t *testing.T, path string) int {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width
}

func TestSavePNGAsksForTheScaleInTheSaveDialogOnly(t *testing.T) {
	dir := t.TempDir()
	saves := &scaleSaves{}
	deps := mathDeps(t)
	deps.Save = saves.save
	withTranscriptDeps(t, "", deps, assistantTurn("$$\\frac{x}{2}$$\n"), func(t *testing.T, h *harness) {
		h.scale(unit.Metric{PxPerDp: 2, PxPerSp: 2})
		h.size = image.Pt(1600, 1200)
		h.settle()
		buttons := h.buttonLabels()
		saves.dest, saves.pick = filepath.Join(dir, "default.png"), 1
		h.click("Save PNG")
		h.settleUntil("Saved the formula as png at 2× to " + saves.dest)
		want := platform.DialogChoice{Label: "Scale", Options: []string{"1×", "2× (this display)", "3×", "4×"}, Default: 1}
		if got := saves.last(t).Choice; got.Label != want.Label || got.Default != want.Default || !slices.Equal(got.Options, want.Options) {
			t.Fatalf("save dialog choice %+v, want %+v", got, want)
		}
		saves.dest, saves.pick = filepath.Join(dir, "large.png"), 3
		h.click("Save PNG")
		h.settleUntil("Saved the formula as png at 4× to " + saves.dest)
		if got := h.buttonLabels(); !slices.Equal(got, buttons) {
			t.Fatalf("the figure action row changed from %q to %q", buttons, got)
		}
		saves.dest, saves.pick = filepath.Join(dir, "never.png"), 9
		h.click("Save PNG")
		h.settleUntil("Export failed: dialog: choice 9 is not one of the 4 options")
	})
	if _, err := os.Stat(filepath.Join(dir, "never.png")); !os.IsNotExist(err) {
		t.Fatalf("an unknown scale wrote the destination: %v", err)
	}
	checkScaledSaves(t, dir, saves)
}

func checkScaledSaves(t *testing.T, dir string, saves *scaleSaves) {
	t.Helper()
	small, large := savedWidth(t, filepath.Join(dir, "default.png")), savedWidth(t, filepath.Join(dir, "large.png"))
	if small <= 0 || large < 2*small-1 || large > 2*small+1 {
		t.Fatalf("PNG widths %d at 2× and %d at 4×; want the 4× export twice as wide", small, large)
	}
	for _, req := range saves.requests {
		if req.Kind != platform.DialogSaveFile || req.Check() != nil {
			t.Fatalf("Save PNG sent an invalid save request %+v", req)
		}
	}
}
