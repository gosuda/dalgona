package figure

import (
	"strings"
	"testing"
)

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
