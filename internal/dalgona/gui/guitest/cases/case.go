//go:build gui

package cases

import (
	"fmt"
	"image"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Case struct {
	Component    int
	Route        string
	State        string
	Step         string
	Scene        guitest.Scene
	HighContrast bool
	Exercise     func(*testing.T, *guitest.Rig)
}

type Viewport struct {
	Size      image.Point
	TextScale float32
	Theme     theme.Name
}

func (c Case) Name() string {
	return fmt.Sprintf("%s/%s/%s", c.Route, c.State, c.Step)
}

func (c Case) Render(t *testing.T, assets guitest.Assets, v Viewport) *image.RGBA {
	t.Helper()
	scene := c.Scene
	scene.Size, scene.TextScale, scene.Theme = v.Size, v.TextScale, v.Theme
	if c.HighContrast {
		scene.Theme = scene.Theme.WithHighContrast()
	}
	rig, err := guitest.New(t, assets, scene)
	if err != nil {
		t.Fatal(err)
	}
	if c.Exercise != nil {
		c.Exercise(t, rig)
	} else if scene.Label == "" {
		t.Fatalf("%s has no observable target", c.Name())
	}
	img, err := rig.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != rig.Size || len(rig.Nodes) == 0 {
		t.Fatalf("%s: got %v with %d semantic nodes, want %v with a visible interface", c.Name(), img.Bounds(), len(rig.Nodes), rig.Size)
	}
	return img
}
