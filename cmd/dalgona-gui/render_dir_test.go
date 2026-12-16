//go:build gui

package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const minDistinctRGBColors = 128

type galleryScene struct {
	name          string
	width         int
	height        int
	theme         theme.Name
	modal         bool
	decision      bool
	paletteQuery  string
	drawer        string
	panel         string
	panelLabel    string
	narrowSidebar bool
}

func galleryScenes() []galleryScene {
	return []galleryScene{
		{name: "wide-dark.png", width: 1280, height: 820, theme: theme.Night},
		{name: "wide-light.png", width: 1280, height: 820, theme: theme.Day},
		{name: "narrow-dark.png", width: 640, height: 820, theme: theme.Night},
		{name: "modal-panel-dark.png", width: 1280, height: 820, theme: theme.Night, modal: true},
		{name: "decision-dark.png", width: 1280, height: 820, theme: theme.Night, decision: true},
		{name: "wide-dark-reduced-transparency.png", width: 1280, height: 820, theme: theme.Night.WithHighContrast()},
		{name: "palette-dark.png", width: 1280, height: 820, theme: theme.Night, paletteQuery: "se"},
		{name: "drawer-dark.png", width: 1280, height: 820, theme: theme.Night, drawer: "changes"},
		{name: "narrow-drawer-dark.png", width: 640, height: 820, theme: theme.Night, narrowSidebar: true},
		{name: "login-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "login", panelLabel: "Signed in"},
		{name: "preset-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "preset", panelLabel: "This thread"},
		{name: "usage-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "usage", panelLabel: "Provider quotas (4)"},
		{name: "agents-topology-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "agents", panelLabel: "Wave 1 (2)"},
		{name: "btw-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "btw", panelLabel: "Answers stay outside the thread journal."},
	}
}

func galleryWindow(t *testing.T, assets guitest.Assets, sc guitest.Scene) *guitest.Rig {
	t.Helper()
	r, err := guitest.New(t, assets, sc)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Empty {
		err = r.Until("connected empty thread lane", func() bool {
			ep := r.View.Endpoints()[0]
			lane := r.View.Lane(guitest.EndpointID)
			return ep.ID == guitest.EndpointID && ep.Live && lane.Loaded && !lane.Loading && lane.Err == nil && len(lane.Rows) == 0
		})
	} else {
		err = r.Wait("Offscreen chrome verification", "claude-sonnet-4", "Context 34% used")
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const galleryDraft = "Add macOS and Windows PR triggers to .github/workflows/ci.yml"

func waitingThread(f *guitest.Fixture) error {
	f.Threads[0].Status = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	return nil
}

func showApproval(r *guitest.Rig) error {
	if err := r.Fixture.Approval(); err != nil {
		return err
	}
	return r.Until("enabled Accept action", func() bool {
		button, ok := r.Button("Accept")
		return ok && !button.Desc.Disabled
	})
}

func openGalleryPanel(r *guitest.Rig, name, label string) error {
	thread := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}
	r.Shell.OpenPanel(shell.Route{Panel: name, Thread: thread})
	return r.Wait(label)
}

func (sc galleryScene) drive(r *guitest.Rig) error {
	switch {
	case sc.decision:
		return showApproval(r)
	case sc.modal:
		if err := r.Click("claude-sonnet-4"); err != nil {
			return err
		}
		return r.Until("model choices", func() bool {
			return r.HasLabel("Claude Sonnet 4") && !r.HasLabel("Loading models…")
		})
	case sc.paletteQuery != "":
		r.Shell.OpenPalette(sc.paletteQuery)
		return r.Wait("Command palette", "Settings")
	case sc.drawer != "":
		r.Shell.OpenDrawer(sc.drawer)
		return r.Wait("Inspection drawer", "internal/dalgona/gui/chrome/surface.go", "Quote")
	case sc.panel != "":
		return openGalleryPanel(r, sc.panel, sc.panelLabel)
	case sc.narrowSidebar:
		r.Shell.ToggleSidebar()
		return r.Wait("Hide sidebar", "Enable macOS and Windows PR CI")
	}
	return nil
}

func capturePNG(t *testing.T, rig *guitest.Rig, dir, name string) string {
	t.Helper()
	img, err := rig.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, name)
	if err := record.WritePNG(path, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func renderGallery(t *testing.T, dir string, scenes []galleryScene) []string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(scenes))
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			window := guitest.Scene{Size: image.Pt(sc.width, sc.height), Theme: sc.theme, Draft: galleryDraft}
			if sc.decision {
				window.Draft, window.Setup = "", waitingThread
			}
			r := galleryWindow(t, assets, window)
			if err := sc.drive(r); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, capturePNG(t, r, dir, sc.name))
		})
	}
	return paths
}

func TestRenderDir(t *testing.T) {
	dir := os.Getenv("DALGONA_GUI_RENDER_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	scenes := galleryScenes()
	paths := renderGallery(t, dir, scenes)
	if len(paths) != len(scenes) {
		t.Fatalf("rendered %d files, want %d", len(paths), len(scenes))
	}
	decoded := make(map[string]image.Image, len(scenes))
	for i, sc := range scenes {
		wantPath := filepath.Join(dir, sc.name)
		if paths[i] != wantPath {
			t.Fatalf("scene %d path = %q, want %q", i, paths[i], wantPath)
		}
		img := decodeRenderedPNG(t, wantPath)
		bounds := img.Bounds()
		if bounds.Dx() != sc.width || bounds.Dy() != sc.height {
			t.Fatalf("%s size = %dx%d, want %dx%d", sc.name, bounds.Dx(), bounds.Dy(), sc.width, sc.height)
		}
		colors := distinctRGBColors(img)
		if colors < minDistinctRGBColors {
			t.Fatalf("%s distinct RGB colors = %d, want >= %d", sc.name, colors, minDistinctRGBColors)
		}
		t.Logf("%s: %dx%d, distinctRGB=%d", sc.name, bounds.Dx(), bounds.Dy(), colors)
		decoded[sc.name] = img
	}
	assertScenesDiffer(t, decoded, "wide-dark.png", "wide-light.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "modal-panel-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "decision-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "wide-dark-reduced-transparency.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "palette-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "drawer-dark.png")
	assertScenesDiffer(t, decoded, "narrow-dark.png", "narrow-drawer-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "preset-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "usage-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "agents-topology-dark.png")
	assertScenesDiffer(t, decoded, "wide-dark.png", "btw-dark.png")
	assertScenesDiffer(t, decoded, "usage-dark.png", "agents-topology-dark.png")
}

func decodeRenderedPNG(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			t.Errorf("close %s: %v", path, closeErr)
		}
	}()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return img
}

func distinctRGBColors(img image.Image) int {
	b := img.Bounds()
	seen := make(map[uint32]struct{}, 1024)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			key := ((r >> 8) << 16) | ((g >> 8) << 8) | (bl >> 8)
			seen[key] = struct{}{}
		}
	}
	return len(seen)
}

func assertScenesDiffer(t *testing.T, images map[string]image.Image, aName, bName string) {
	t.Helper()
	a, b := images[aName], images[bName]
	if a.Bounds() != b.Bounds() {
		return
	}
	diff := countDifferingPixels(a, b)
	if diff < 1000 {
		t.Fatalf("%s and %s differ by only %d pixels, want >= 1000", aName, bName, diff)
	}
}

func countDifferingPixels(a, b image.Image) int {
	bounds := a.Bounds()
	diff := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if pixelRGB(a, x, y) != pixelRGB(b, x, y) {
				diff++
			}
		}
	}
	return diff
}

func pixelRGB(img image.Image, x, y int) uint32 {
	r, g, b, _ := img.At(x, y).RGBA()
	return ((r >> 8) << 16) | ((g >> 8) << 8) | (b >> 8)
}

func TestConfigureHeadlessEnv(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only EGL environment fallback")
	}
	t.Run("sets surfaceless when headless", func(t *testing.T) {
		t.Setenv("EGL_PLATFORM", "")
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "")
		t.Setenv("DISPLAY", "")
		t.Setenv("WAYLAND_DISPLAY", "")
		record.ConfigureHeadlessEnv()
		if got := os.Getenv("EGL_PLATFORM"); got != "surfaceless" {
			t.Fatalf("EGL_PLATFORM = %q, want surfaceless", got)
		}
		if got := os.Getenv("LIBGL_ALWAYS_SOFTWARE"); got != "1" {
			t.Fatalf("LIBGL_ALWAYS_SOFTWARE = %q, want 1", got)
		}
	})
	t.Run("preserves preset EGL_PLATFORM", func(t *testing.T) {
		t.Setenv("EGL_PLATFORM", "gbm")
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "")
		t.Setenv("DISPLAY", "")
		t.Setenv("WAYLAND_DISPLAY", "")
		record.ConfigureHeadlessEnv()
		if got := os.Getenv("EGL_PLATFORM"); got != "gbm" {
			t.Fatalf("EGL_PLATFORM = %q, want gbm", got)
		}
	})
	t.Run("respects active DISPLAY", func(t *testing.T) {
		t.Setenv("EGL_PLATFORM", "")
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "")
		t.Setenv("DISPLAY", ":0")
		t.Setenv("WAYLAND_DISPLAY", "")
		record.ConfigureHeadlessEnv()
		if got := os.Getenv("EGL_PLATFORM"); got != "" {
			t.Fatalf("EGL_PLATFORM = %q, want empty", got)
		}
	})
}
