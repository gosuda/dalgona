package svgrender

import (
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
)

func testGoFonts() Fonts {
	return Fonts{
		Sans: map[int][]byte{400: goregular.TTF, 700: gobold.TTF},
		Mono: map[int][]byte{400: gomono.TTF, 700: gomonobold.TTF},
	}
}

func testGoFaces(t *testing.T) *TextFaces {
	t.Helper()
	faces, err := NewTextFaces(testGoFonts())
	if err != nil {
		t.Fatalf("load gofont faces: %v", err)
	}
	return faces
}

func TestMatchWeightFollowsTheCSSWeightRules(t *testing.T) {
	cases := []struct {
		have       []int
		want, pick int
	}{
		{[]int{400, 600, 700}, 100, 400},
		{[]int{400, 600, 700}, 400, 400},
		{[]int{400, 600, 700}, 450, 400},
		{[]int{400, 600, 700}, 500, 400},
		{[]int{400, 600, 700}, 550, 600},
		{[]int{400, 600, 700}, 650, 700},
		{[]int{400, 600, 700}, 900, 700},
		{[]int{400, 700}, 600, 700},
		{[]int{300, 500}, 400, 500},
		{[]int{300, 600}, 450, 300},
		{[]int{500, 700}, 300, 500},
	}
	for _, c := range cases {
		if got := matchWeight(c.have, c.want); got != c.pick {
			t.Errorf("weights %v at %d pick %d, want %d", c.have, c.want, got, c.pick)
		}
	}
}

func TestNewTextFacesSupportsOptionalHangul(t *testing.T) {
	faces := testGoFaces(t)
	if faces.Face(400, false) == nil || faces.Face(700, false) == nil || faces.Face(400, true) == nil {
		t.Fatal("missing resolved face")
	}
	if faces.Face(400, false) == faces.Face(700, false) || faces.Face(400, false) == faces.Face(400, true) {
		t.Fatal("regular, bold, and mono share one face")
	}
	if _, err := NewTextFaces(Fonts{}); err == nil {
		t.Fatal("empty fonts must fail")
	}
}
