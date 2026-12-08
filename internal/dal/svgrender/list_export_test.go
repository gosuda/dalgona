package svgrender

import (
	"bytes"
	"errors"
	"image/png"
	"testing"
)

func TestRenderPNGRasterizesShapesAndText(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60">` +
		`<rect x="4" y="4" width="112" height="52" rx="6" fill="#224466" stroke="#ffffff" stroke-width="2"/>` +
		`<text x="60" y="36" text-anchor="middle" font-size="16" fill="#ffffff">hello</text>` +
		`</svg>`
	var out bytes.Buffer
	if err := RenderPNG(&out, []byte(src), RenderOptions{
		Decode: DecodeOptions{Profile: ProfileSVG},
		Faces:  testGoFaces(t),
		Scale:  2,
	}); err != nil {
		t.Fatalf("RenderPNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 240 || b.Dy() != 120 {
		t.Fatalf("png bounds = %v, want 240x120", b)
	}
}

func TestExportWriterEnforcesByteLimit(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" width="80" height="40"><rect width="80" height="40" fill="#123456"/></svg>`
	list, err := DecodeSVG([]byte(src), DecodeOptions{Profile: ProfileSVG})
	if err != nil {
		t.Fatalf("DecodeSVG: %v", err)
	}
	img, err := newListImage(list, nil, 1)
	if err != nil {
		t.Fatalf("newListImage: %v", err)
	}
	var out bytes.Buffer
	err = png.Encode(&exportWriter{w: &out, left: 40}, img)
	if !errors.Is(err, errFigureTooLarge) || out.Len() > 40 {
		t.Fatalf("byte-limited export = %v (%d bytes), want errFigureTooLarge within 40 bytes", err, out.Len())
	}
}

func TestTextPlacerSeparatesWeightAndMonoFaces(t *testing.T) {
	faces := testGoFaces(t)
	runs := []TextRun{
		{Text: "Dalgona", Size: 20, Weight: 400, Face: FaceSans},
		{Text: "Dalgona", Size: 20, Weight: 700, Face: FaceSans},
		{Text: "Dalgona", Size: 20, Weight: 400, Face: FaceMono},
	}
	p := textPlacer{faces: faces}
	p.measure(runs)
	for i, r := range runs {
		want := faces.Face(int(r.Weight), r.Face == FaceMono).MeasureText(r.Text, r.Size).Width
		if got := p.metrics[i].Width; got != want {
			t.Errorf("run %d width = %v, want %v", i, got, want)
		}
	}
	if p.metrics[0].Width == p.metrics[1].Width || p.metrics[0].Width == p.metrics[2].Width {
		t.Fatalf("export widths %v do not separate regular, bold, and mono faces", p.metrics)
	}
}
