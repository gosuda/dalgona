//go:build gui

package gallery

import (
	"bufio"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
)

type frameSpec struct {
	key  string
	size image.Point
}

type frameSet struct {
	root     *os.Root
	info     fs.FileInfo
	renderer string
	digests  map[string]string
}

func compareFrames(reference, candidate string, expected []frameSpec) error {
	entries, manifests, err := frameInventory(expected)
	if err != nil {
		return err
	}
	ref, err := os.OpenRoot(reference)
	if err != nil {
		return err
	}
	defer func() { _ = ref.Close() }()
	cand, err := os.OpenRoot(candidate)
	if err != nil {
		return err
	}
	defer func() { _ = cand.Close() }()
	before, after := frameSet{root: ref}, frameSet{root: cand}
	for _, s := range []*frameSet{&before, &after} {
		s.info, err = s.root.Stat(".")
		if err != nil {
			return err
		}
		if err := s.readMetadata(entries, manifests); err != nil {
			return fmt.Errorf("%s: %w", s.root.Name(), err)
		}
	}
	if os.SameFile(before.info, after.info) {
		return errors.New("reference and candidate must be distinct directories")
	}
	if before.renderer != after.renderer {
		return errors.New("reference and candidate renderer.txt differ")
	}
	return compareFramePixels(before, after, expected)
}

func compareFramePixels(before, after frameSet, expected []frameSpec) error {
	var drift []error
	for _, frame := range expected {
		if err := compareFrame(before, after, frame); err != nil {
			drift = append(drift, fmt.Errorf("%s: %w", frame.key, err))
		}
		if len(drift) == 8 {
			return fmt.Errorf("stopped after eight frame failures:\n%w", errors.Join(drift...))
		}
	}
	return errors.Join(drift...)
}

func frameInventory(expected []frameSpec) (map[string]fs.FileMode, map[string]int64, error) {
	if len(expected) == 0 {
		return nil, nil, errors.New("empty frame inventory")
	}
	entries := map[string]fs.FileMode{".": fs.ModeDir, "renderer.txt": 0}
	manifests := map[string]int64{}
	for _, frame := range expected {
		key := frame.key
		if !fs.ValidPath(key) || strings.Count(key, "/") != 4 || !strings.HasSuffix(key, ".png") {
			return nil, nil, fmt.Errorf("invalid frame key %q", key)
		}
		if _, exists := entries[key]; exists {
			return nil, nil, fmt.Errorf("duplicate frame key %q", key)
		}
		entries[key] = 0
		for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
			entries[dir] = fs.ModeDir
		}
		view, _, _ := strings.Cut(key, "/")
		manifest := view + "/frames.sha256"
		entries[manifest] = 0
		manifests[manifest] += 64 + 2 + int64(len(key)) + 1
	}
	return entries, manifests, nil
}

const (
	rendererVersion = `[0-9]+\.[0-9]+\.[0-9]+`
	rendererModule  = ` v` + rendererVersion + `(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?\n`
	rendererHash    = `[0-9a-f]{64}  `
	rendererLibrary = rendererHash + `/([^/\s]+/)*`
)

var rendererRecord = regexp.MustCompile(
	`^RGBA SHA-256 v1; Mesa llvmpipe; locale en; density 1; tags gui(,nowayland|,nox11)?(,novulkan)?\n` +
		`linux\namd64\ngo` + rendererVersion + `\n` +
		`gioui\.org` + rendererModule +
		`github\.com/go-text/typesetting` + rendererModule +
		rendererHash + `internal/dalgona/gui/platform/fontfaces/SHA256SUMS\n` +
		rendererLibrary + `libEGL_mesa\.so\.0\n` +
		rendererLibrary + `dri/swrast_dri\.so\n` +
		`(` + rendererLibrary + `libgallium-[^/\s]+\.so\n)+$`)

func (s *frameSet) readMetadata(entries map[string]fs.FileMode, manifests map[string]int64) error {
	err := fs.WalkDir(s.root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if mode, ok := entries[name]; !ok || entry.Type() != mode {
			return fmt.Errorf("unexpected entry %q (%s)", name, entry.Type())
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.renderer, err = readFrameText(s.root, "renderer.txt", 64<<10)
	if err != nil {
		return err
	}
	if !rendererRecord.MatchString(s.renderer) {
		return errors.New("invalid renderer.txt: expected Linux amd64 Mesa llvmpipe profile, versions and SHA-256 fingerprints")
	}
	s.digests = make(map[string]string)
	for name, size := range manifests {
		if err := s.readManifest(name, size, entries); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func readFrameText(root *os.Root, name string, limit int64) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("%s exceeds %d bytes", name, limit)
	}
	return string(data), nil
}

var frameRow = regexp.MustCompile(`^([0-9a-f]{64})  (.+\.png)\n$`)

func (s *frameSet) readManifest(name string, size int64, entries map[string]fs.FileMode) error {
	data, err := readFrameText(s.root, name, size)
	if err != nil {
		return err
	}
	prefix := path.Dir(name) + "/"
	for line := range strings.Lines(data) {
		row := frameRow.FindStringSubmatch(line)
		if row == nil {
			return errors.New("invalid SHA-256 record")
		}
		key := row[2]
		if _, ok := entries[key]; !ok || !strings.HasPrefix(key, prefix) {
			return fmt.Errorf("unexpected key %.256q", key)
		}
		if s.digests[key] != "" {
			return fmt.Errorf("duplicate key %q", key)
		}
		s.digests[key] = row[1]
	}
	if int64(len(data)) != size {
		return errors.New("incomplete SHA-256 manifest")
	}
	return nil
}

func readFramePNG(root *os.Root, key string) (*image.RGBA, error) {
	f, err := root.Open(key)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(io.NewSectionReader(f, 0, 32<<20))
	if err != nil {
		return nil, err
	}
	if cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, fmt.Errorf("oversized PNG: %dx%d", cfg.Width, cfg.Height)
	}
	r := bufio.NewReader(f)
	img, err := png.Decode(r)
	if err != nil {
		return nil, err
	}
	if _, err := r.Peek(1); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after PNG")
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba, nil
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	return rgba, nil
}

func compareFrame(before, after frameSet, frame frameSpec) error {
	key := frame.key
	a, err := readFramePNG(before.root, key)
	if err != nil {
		return fmt.Errorf("reference: %w", err)
	}
	b, err := readFramePNG(after.root, key)
	if err != nil {
		return fmt.Errorf("candidate: %w", err)
	}
	left, right := frameDigest(a), frameDigest(b)
	if left != right {
		return fmt.Errorf("changed pixels %v (reference %v, candidate %v)", changedBounds(a, b), a.Rect.Size(), b.Rect.Size())
	}
	if a.Rect.Size() != frame.size || b.Rect.Size() != frame.size {
		return fmt.Errorf("wrong viewport size: reference %v, candidate %v, expected %v", a.Rect.Size(), b.Rect.Size(), frame.size)
	}
	if left != before.digests[key] {
		return errors.New("reference PNG does not match its manifest")
	}
	if right != after.digests[key] {
		return errors.New("candidate PNG does not match its manifest")
	}
	return nil
}

func changedBounds(a, b *image.RGBA) image.Rectangle {
	var changed image.Rectangle
	bounds := a.Rect.Union(b.Rect)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			p := image.Pt(x, y)
			if p.In(a.Rect) != p.In(b.Rect) || a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				changed = changed.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return changed
}
