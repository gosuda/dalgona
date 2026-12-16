//go:build gui

package gallery

import (
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"testing"
)

func frameDigest(img *image.RGBA) string {
	h := sha256.New()
	bounds := img.Bounds()
	fmt.Fprintf(h, "%dx%d\n", bounds.Dx(), bounds.Dy())
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		start := img.PixOffset(bounds.Min.X, y)
		h.Write(img.Pix[start : start+4*bounds.Dx()])
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestGalleryCanonicalPixels(t *testing.T) {
	page := image.NewRGBA(image.Rect(0, 0, 5, 4))
	cropped := page.SubImage(image.Rect(1, 1, 3, 3)).(*image.RGBA)
	blank := image.NewRGBA(image.Rect(0, 0, 2, 2))
	before := frameDigest(blank)
	page.SetRGBA(3, 2, color.RGBA{A: 255})
	if frameDigest(cropped) != before {
		t.Fatal("stride padding or origin changed the visible frame digest")
	}
	if frameDigest(image.NewRGBA(image.Rect(0, 0, 4, 1))) == before {
		t.Fatal("the same bytes at a different aspect ratio matched")
	}
	cropped.SetRGBA(2, 2, color.RGBA{A: 1})
	if frameDigest(cropped) == before {
		t.Fatal("changing the last pixel left the frame digest unchanged")
	}
}
