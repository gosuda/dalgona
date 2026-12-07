package figure

import (
	"strings"
	"testing"
)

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

func TestTextFacesResolveEveryWeightAsGioDoes(t *testing.T) {
	faces := testFaces(t)
	for _, weight := range []int{-5, 0, 1, 450, 1000, 5000} {
		for _, mono := range []bool{false, true} {
			if faces.Face(weight, mono) == nil {
				t.Fatalf("weight %d mono %v has no face", weight, mono)
			}
		}
	}
	if faces.Face(400, false) == faces.Face(700, false) || faces.Face(400, false) == faces.Face(400, true) {
		t.Fatal("regular, bold, and code text share one face")
	}
	for _, weight := range []int{450, 550, 650, 950} {
		if faces.Face(weight, false) != faces.Face(400, false) {
			t.Errorf("weight %d does not draw as 400, but Gio v0.10.3 maps every weight off the 100 steps to its normal weight", weight)
		}
	}
}

func TestTextFacesRefuseMissingHangulFaces(t *testing.T) {
	fonts := testFonts()
	fonts.Hangul = nil
	if _, err := NewTextFaces(fonts); err == nil || !strings.Contains(err.Error(), "Hangul") {
		t.Fatalf("faces without Pretendard = %v, want a refusal that names the Hangul faces", err)
	}
}
