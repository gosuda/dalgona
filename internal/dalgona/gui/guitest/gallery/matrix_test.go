//go:build gui

package gallery

import (
	"fmt"
	"image"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type display struct {
	id   string
	view cases.Viewport
}

func displays() []display {
	var list []display
	for _, size := range []image.Point{{X: 1280, Y: 800}, {X: 900, Y: 600}, {X: 320, Y: 320}} {
		for _, scale := range []float32{1, 2} {
			for _, pair := range []struct {
				name    string
				palette theme.Name
			}{{"day", theme.Day}, {"night", theme.Night}} {
				id := fmt.Sprintf("%dx%d-%s-%gx", size.X, size.Y, pair.name, scale)
				list = append(list, display{id, cases.Viewport{Size: size, TextScale: scale, Theme: pair.palette}})
			}
		}
	}
	standard := image.Pt(1280, 800)
	return append(list,
		display{"1280x800-soft-day-1x", cases.Viewport{Size: standard, TextScale: 1, Theme: theme.SoftDay}},
		display{"1280x800-soft-night-1x", cases.Viewport{Size: standard, TextScale: 1, Theme: theme.SoftNight}},
		display{"1280x800-high-contrast-day-1x", cases.Viewport{Size: standard, TextScale: 1, Theme: theme.Day.WithHighContrast()}},
		display{"1280x800-high-contrast-night-1x", cases.Viewport{Size: standard, TextScale: 1, Theme: theme.Night.WithHighContrast()}},
	)
}

func (d display) scenes() []cases.Case {
	scenes := catalog()
	if d.view.Theme == theme.Day || d.view.Theme == theme.Night {
		return scenes
	}
	seen := map[string]bool{}
	selected := scenes[:0]
	for _, sc := range scenes {
		key := fmt.Sprintf("%d/%s", sc.Component, sc.Route)
		if seen[key] && !sc.HighContrast && !sc.Scene.Moving {
			continue
		}
		seen[key] = true
		sc.Scene.Opaque = true
		selected = append(selected, sc)
	}
	return selected
}

func TestGalleryViewportCoverage(t *testing.T) {
	seen := make(map[string]bool)
	for _, d := range displays() {
		if seen[d.id] {
			t.Fatalf("duplicate viewport %q", d.id)
		}
		seen[d.id] = true
		if err := inventory(d.scenes()); err != nil {
			t.Fatalf("%s: %v", d.id, err)
		}
	}
	for _, size := range []string{"320x320", "900x600", "1280x800"} {
		for _, suffix := range []string{"-day-1x", "-night-1x", "-day-2x", "-night-2x"} {
			if !seen[size+suffix] {
				t.Errorf("missing full viewport %s%s", size, suffix)
			}
		}
	}
}
