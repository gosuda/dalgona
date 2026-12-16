//go:build gui && guigallery

package gallery

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
)

func frameName(sc cases.Case) string {
	return fmt.Sprintf("C%02d/%s.png", sc.Component, sc.Name())
}

func TestDesktopGallery(t *testing.T) {
	root := os.Getenv("DALGONA_GUI_RENDER_DIR")
	if !filepath.IsAbs(root) {
		t.Fatal("use just desktop-capture with a new destination")
	}
	if err := inventory(catalog()); err != nil {
		t.Fatal(err)
	}
	for _, d := range displays() {
		t.Run(d.id, func(t *testing.T) {
			captureViewport(t, d, filepath.Join(root, d.id))
		})
	}
}

func captureViewport(t *testing.T, d display, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	scenes := d.scenes()
	digests := make([]string, 0, len(scenes))
	for _, sc := range scenes {
		t.Run(sc.Name(), func(t *testing.T) {
			img := sc.Render(t, assets, d.view)
			if img.Bounds().Size() != d.view.Size {
				t.Fatalf("scene ended at %v, want %v", img.Bounds().Size(), d.view.Size)
			}
			name := frameName(sc)
			saveFrame(t, filepath.Join(dir, filepath.FromSlash(name)), img)
			digests = append(digests, fmt.Sprintf("%s  %s/%s", frameDigest(img), d.id, name))
		})
	}
	if t.Failed() || len(digests) != len(scenes) {
		t.Fatalf("captured %d of %d complete scenes in %s", len(digests), len(scenes), dir)
	}
	slices.Sort(digests)
	if err := os.WriteFile(filepath.Join(dir, "frames.sha256"), []byte(strings.Join(digests, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d frames in %s", len(digests), dir)
}

func saveFrame(t *testing.T, path string, img *image.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := record.WritePNG(path, img); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopGalleryMatch(t *testing.T) {
	var expected []frameSpec
	for _, d := range displays() {
		for _, sc := range d.scenes() {
			expected = append(expected, frameSpec{d.id + "/" + frameName(sc), d.view.Size})
		}
	}
	if err := compareFrames(os.Getenv("DALGONA_GUI_REFERENCE_DIR"), os.Getenv("DALGONA_GUI_RENDER_DIR"), expected); err != nil {
		t.Fatal(err)
	}
	t.Logf("verified %d canonical frames", len(expected))
}
