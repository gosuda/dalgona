//go:build gui

package gallery

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	driftKey      = "320x320-night-2x/C15/approval/live/arrival.png"
	driftManifest = "320x320-night-2x/frames.sha256"
	driftDay      = "320x320-day-2x/C15/approval/live/arrival.png"
)

var driftRenderer = `RGBA SHA-256 v1; Mesa llvmpipe; locale en; density 1; tags gui
linux
amd64
go1.27.5
gioui.org v0.10.3
github.com/go-text/typesetting v0.3.5
` + strings.Repeat("a", 64) + "  internal/dalgona/gui/platform/fontfaces/SHA256SUMS\n" +
	strings.Repeat("b", 64) + "  /opt/mesa/libEGL_mesa.so.0\n" +
	strings.Repeat("c", 64) + "  /opt/mesa/dri/swrast_dri.so\n" +
	strings.Repeat("d", 64) + "  /opt/mesa/libgallium-26.2.4-1test~1.so\n"

func driftExpected(keys ...string) []frameSpec {
	frames := make([]frameSpec, len(keys))
	for i, key := range keys {
		frames[i] = frameSpec{key, image.Pt(320, 320)}
	}
	return frames
}

func writeDriftFile(t *testing.T, root, name string, data []byte) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func driftPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func driftMatrix(t *testing.T, img *image.RGBA, keys ...string) string {
	t.Helper()
	root := t.TempDir()
	writeDriftFile(t, root, "renderer.txt", []byte(driftRenderer))
	data := driftPNG(t, img)
	digest := frameDigest(img)
	manifests := map[string]string{}
	for _, key := range keys {
		writeDriftFile(t, root, key, data)
		view, _, _ := strings.Cut(key, "/")
		manifests[view] += digest + "  " + key + "\n"
	}
	for view, rows := range manifests {
		writeDriftFile(t, root, view+"/frames.sha256", []byte(rows))
	}
	return root
}

func TestGalleryCompareCanonicalIdentity(t *testing.T) {
	const other = "320x320-night-2x/C15/approval/live/details.png"
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	img.SetRGBA(2, 1, color.RGBA{R: 128, A: 128})
	ref := driftMatrix(t, img, driftKey, other, driftDay)
	candidate := driftMatrix(t, img, driftDay, other, driftKey)
	straight := image.NewNRGBA(img.Bounds())
	straight.SetNRGBA(2, 1, color.NRGBA{R: 255, A: 128})
	straight.SetNRGBA(1, 0, color.NRGBA{G: 255})
	writeDriftFile(t, candidate, driftKey, driftPNG(t, straight))
	keys := driftExpected(driftKey, other, driftDay)
	if err := compareFrames(ref, candidate, keys); err != nil {
		t.Fatalf("identical visible pixels with different encoding and row order: %v", err)
	}
	if err := compareFrames(ref, ref+string(filepath.Separator)+".", keys); err == nil {
		t.Fatal("accepted a comparison against the same directory")
	}
	if err := compareFrames(ref, candidate, append(keys, keys[0])); err == nil {
		t.Fatal("accepted a duplicate required key")
	}
}

func TestGalleryDriftOnePixel(t *testing.T) {
	before := image.NewRGBA(image.Rect(0, 0, 320, 320))
	after := image.NewRGBA(before.Bounds())
	after.SetRGBA(319, 319, color.RGBA{A: 1})
	ref := driftMatrix(t, before, driftKey)
	candidate := driftMatrix(t, after, driftKey)
	for _, recorded := range []*image.RGBA{after, before} {
		row := frameDigest(recorded) + "  " + driftKey + "\n"
		writeDriftFile(t, candidate, driftManifest, []byte(row))
		err := compareFrames(ref, candidate, driftExpected(driftKey))
		if err == nil || !strings.Contains(err.Error(), driftKey) || !strings.Contains(err.Error(), "(319,319)-(320,320)") {
			t.Fatalf("last pixel not localized with recorded digest %s: %v", frameDigest(recorded), err)
		}
		assertDriftRetained(t, ref, before, frameDigest(before)+"  "+driftKey+"\n")
		assertDriftRetained(t, candidate, after, row)
	}
}

func assertDriftRetained(t *testing.T, root string, img *image.RGBA, row string) {
	t.Helper()
	for name, want := range map[string][]byte{driftKey: driftPNG(t, img), driftManifest: []byte(row)} {
		got, readErr := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if readErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("comparison altered %s: %v", name, readErr)
		}
	}
}

func TestGalleryDriftExactBounds(t *testing.T) {
	before := image.NewRGBA(image.Rect(0, 0, 320, 320))
	ref := driftMatrix(t, before, driftKey)
	changed := image.NewRGBA(before.Bounds())
	changed.SetRGBA(1, 2, color.RGBA{A: 255})
	changed.SetRGBA(2, 0, color.RGBA{A: 255})
	for bounds, img := range map[string]*image.RGBA{
		"(1,0)-(3,3)":       changed,
		"(320,0)-(321,320)": image.NewRGBA(image.Rect(0, 0, 321, 320)),
	} {
		err := compareFrames(ref, driftMatrix(t, img, driftKey), driftExpected(driftKey))
		if err == nil || !strings.Contains(err.Error(), bounds) {
			t.Errorf("want changed region %s, got %v", bounds, err)
		}
	}
}

func TestGalleryCompareRequiresCompleteMatrix(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	keys := []string{driftKey, driftDay}
	expected := driftExpected(keys...)
	ref := driftMatrix(t, img, keys...)
	for _, name := range []string{driftKey, driftManifest, "renderer.txt"} {
		candidate := driftMatrix(t, img, keys...)
		if err := os.Remove(filepath.Join(candidate, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
		if err := compareFrames(ref, candidate, expected); err == nil {
			t.Errorf("accepted missing %s", name)
		}
	}
	incomplete := driftMatrix(t, img, driftKey)
	if err := compareFrames(incomplete, driftMatrix(t, img, driftKey), expected); err == nil {
		t.Fatal("two recordings missing the same viewport passed")
	}
	if err := compareFrames(ref, driftMatrix(t, img, keys...), driftExpected(driftKey)); err == nil {
		t.Fatal("two recordings with the same unexpected viewport passed")
	}
}

func TestGalleryCompareRejectsCorruption(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	digest := frameDigest(img)
	row := digest + "  " + driftKey + "\n"
	ref := driftMatrix(t, img, driftKey)
	for _, tc := range []struct{ fault, name, data string }{
		{"renderer mismatch", "renderer.txt", strings.Replace(driftRenderer, "go1.27.5", "go1.27.6", 1)},
		{"corrupt PNG", driftKey, "not a PNG"},
		{"extra PNG", "320x320-night-2x/C15/approval/live/extra.png", string(driftPNG(t, img))},
		{"extra file", "readme", "untracked"},
		{"missing row", driftManifest, ""},
		{"duplicate row", driftManifest, row + row},
		{"wrong viewport", driftManifest, digest + "  " + driftDay + "\n"},
		{"missing LF", driftManifest, strings.TrimSuffix(row, "\n")},
		{"CRLF", driftManifest, strings.TrimSuffix(row, "\n") + "\r\n"},
		{"single space", driftManifest, digest + " " + driftKey + "\n"},
		{"stale digest", driftManifest, strings.Repeat("0", 64) + "  " + driftKey + "\n"},
		{"uppercase digest", driftManifest, strings.ToUpper(digest) + "  " + driftKey + "\n"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			candidate := driftMatrix(t, img, driftKey)
			writeDriftFile(t, candidate, tc.name, []byte(tc.data))
			if err := compareFrames(ref, candidate, driftExpected(driftKey)); err == nil {
				t.Fatalf("accepted %s in %s", tc.fault, tc.name)
			}
		})
	}
}

func TestGalleryCompareRejectsOversizedPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1<<16, 1))
	ref := driftMatrix(t, img, driftKey)
	candidate := driftMatrix(t, img, driftKey)
	if err := compareFrames(ref, candidate, []frameSpec{{driftKey, img.Bounds().Size()}}); err == nil {
		t.Fatal("accepted a pair of matching 65536-pixel-wide frames")
	}
}

func TestGalleryCompareRejectsMatchingBadMetadata(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	for name, data := range map[string]string{
		"renderer.txt": " \n",
		driftManifest:  strings.Repeat("0", 64) + "  " + driftKey + "\n",
	} {
		ref := driftMatrix(t, img, driftKey)
		candidate := driftMatrix(t, img, driftKey)
		writeDriftFile(t, ref, name, []byte(data))
		writeDriftFile(t, candidate, name, []byte(data))
		if err := compareFrames(ref, candidate, driftExpected(driftKey)); err == nil {
			t.Errorf("identical corrupt %s passed", name)
		}
	}
}

func TestGalleryCompareRequiresRendererProfile(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	ref := driftMatrix(t, img, driftKey)
	candidate := driftMatrix(t, img, driftKey)
	profile := strings.Replace(driftRenderer, "tags gui\n", "tags gui,nox11,novulkan\n", 1) +
		strings.Repeat("e", 64) + "  /opt/mesa/libgallium-27.0.so\n"
	writeDriftFile(t, ref, "renderer.txt", []byte(profile))
	writeDriftFile(t, candidate, "renderer.txt", []byte(profile))
	if err := compareFrames(ref, candidate, driftExpected(driftKey)); err != nil {
		t.Fatalf("valid renderer with multiple Gallium libraries: %v", err)
	}
	invalid := map[string]string{
		"hardware":            "hardware\n",
		"driver":              strings.Replace(driftRenderer, "llvmpipe", "hardware", 1),
		"architecture":        strings.Replace(driftRenderer, "amd64", "arm64", 1),
		"Go version":          strings.Replace(driftRenderer, "go1.27.5", "go", 1),
		"Gio version":         strings.Replace(driftRenderer, "v0.10.3", "unknown", 1),
		"typesetting version": strings.Replace(driftRenderer, "v0.3.5", "v", 1),
		"font digest":         strings.Replace(driftRenderer, strings.Repeat("a", 64), "abcd", 1),
		"library digest":      strings.Replace(driftRenderer, strings.Repeat("b", 64), strings.Repeat("z", 64), 1),
		"library identity":    strings.Replace(driftRenderer, "swrast_dri.so", "other.so", 1),
		"truncated":           strings.TrimSuffix(driftRenderer, "\n"),
	}
	for line := range strings.Lines(driftRenderer) {
		invalid["missing "+strings.TrimSpace(line)] = strings.Replace(driftRenderer, line, "", 1)
	}
	for fault, record := range invalid {
		writeDriftFile(t, ref, "renderer.txt", []byte(record))
		writeDriftFile(t, candidate, "renderer.txt", []byte(record))
		err := compareFrames(ref, candidate, driftExpected(driftKey))
		if err == nil || !strings.Contains(err.Error(), "renderer.txt") {
			t.Errorf("%s: expected rejection of identical invalid renderer records, got %v", fault, err)
		}
	}
}

func TestGalleryCompareRejectsWrongViewport(t *testing.T) {
	for _, size := range []image.Point{{X: 4, Y: 3}, {X: 319, Y: 320}, {X: 320, Y: 319}} {
		img := image.NewRGBA(image.Rectangle{Max: size})
		ref := driftMatrix(t, img, driftKey)
		candidate := driftMatrix(t, img, driftKey)
		err := compareFrames(ref, candidate, driftExpected(driftKey))
		if err == nil || !strings.Contains(err.Error(), driftKey) || !strings.Contains(err.Error(), size.String()) {
			t.Errorf("expected matching %v frames to fail for %s, got %v", size, driftKey, err)
		}
	}
	const wide = "900x600-night-2x/C15/approval/live/arrival.png"
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	ref := driftMatrix(t, img, driftKey, wide)
	candidate := driftMatrix(t, img, driftKey, wide)
	expected := []frameSpec{{driftKey, image.Pt(320, 320)}, {wide, image.Pt(900, 600)}}
	err := compareFrames(ref, candidate, expected)
	if err == nil || !strings.Contains(err.Error(), wide) || strings.Contains(err.Error(), driftKey) {
		t.Errorf("expected only the 900x600 viewport to fail, got %v", err)
	}
}
