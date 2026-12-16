//go:build gui

package record

import (
	"cmp"
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/semantic"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func ConfigureHeadlessEnv() {
	if runtime.GOOS != "linux" {
		return
	}
	if os.Getenv("EGL_PLATFORM") != "" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return
	}
	_ = os.Setenv("EGL_PLATFORM", "surfaceless")
	if os.Getenv("LIBGL_ALWAYS_SOFTWARE") == "" {
		_ = os.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
}

type Recorder struct {
	ops    op.Ops
	Router input.Router
	framed bool
	Nodes  []input.SemanticNode
	Metric unit.Metric
	Size   image.Point
	Now    time.Time
}

func New(t testing.TB, size image.Point, density, textScale float32) *Recorder {
	t.Helper()
	density, textScale = cmp.Or(density, 1), cmp.Or(textScale, 1)
	metric := unit.Metric{PxPerDp: density, PxPerSp: density * textScale}
	pixels := image.Pt(metric.Dp(unit.Dp(size.X)), metric.Dp(unit.Dp(size.Y)))
	if density <= 0 || textScale <= 0 || pixels.X <= 0 || pixels.Y <= 0 {
		t.Fatalf("invalid viewport %v at density %g, text scale %g", size, density, textScale)
	}
	return &Recorder{Size: pixels, Metric: metric}
}

func (r *Recorder) Begin() layout.Context {
	r.ops.Reset()
	return layout.Context{
		Ops: &r.ops, Now: r.Now, Metric: r.Metric, Constraints: layout.Exact(r.Size),
		Source: r.Router.Source(), Locale: system.Locale{Language: "en"},
	}
}

func (r *Recorder) End() {
	r.Router.Frame(&r.ops)
	r.Nodes = r.Router.AppendSemantics(r.Nodes[:0])
	r.framed = true
}

func (r *Recorder) HasLabel(fragment string) bool {
	return fragment != "" && slices.ContainsFunc(r.Nodes, func(n input.SemanticNode) bool {
		return strings.Contains(n.Desc.Label, fragment)
	})
}

func (r *Recorder) Button(label string) (input.SemanticNode, bool) {
	for _, n := range r.Nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Label == label {
			return n, true
		}
	}
	return input.SemanticNode{}, false
}

func (r *Recorder) Capture() (*image.RGBA, error) {
	if !r.framed {
		return nil, fmt.Errorf("no frame to capture")
	}
	ConfigureHeadlessEnv()
	width, height := r.Size.X, r.Size.Y
	w, err := headless.NewWindow(width, height)
	if err != nil {
		return nil, fmt.Errorf("open headless window: %w", err)
	}
	defer w.Release()
	if err := w.Frame(&r.ops); err != nil {
		return nil, fmt.Errorf("render headless frame: %w", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := w.Screenshot(img); err != nil {
		return nil, fmt.Errorf("capture headless screenshot: %w", err)
	}
	return img, nil
}

func WritePNG(path string, img image.Image) (retErr error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create png %s: %w", path, err)
	}
	defer func() {
		if closeErr := f.Close(); retErr == nil && closeErr != nil {
			retErr = fmt.Errorf("close png %s: %w", path, closeErr)
		}
	}()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode png %s: %w", path, err)
	}
	return nil
}
