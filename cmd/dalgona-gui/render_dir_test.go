//go:build gui

package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const minDistinctRGBColors = 128

func TestRenderDir(t *testing.T) {
	dir := os.Getenv("DALGONA_GUI_RENDER_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	paths, err := renderScenesToDir(dir)
	if err != nil {
		t.Fatalf("renderScenesToDir(%q): %v", dir, err)
	}
	scenes := defaultRenderScenes()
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
		configureHeadlessEnv()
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
		configureHeadlessEnv()
		if got := os.Getenv("EGL_PLATFORM"); got != "gbm" {
			t.Fatalf("EGL_PLATFORM = %q, want gbm", got)
		}
	})
	t.Run("respects active DISPLAY", func(t *testing.T) {
		t.Setenv("EGL_PLATFORM", "")
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "")
		t.Setenv("DISPLAY", ":0")
		t.Setenv("WAYLAND_DISPLAY", "")
		configureHeadlessEnv()
		if got := os.Getenv("EGL_PLATFORM"); got != "" {
			t.Fatalf("EGL_PLATFORM = %q, want empty", got)
		}
	})
}
