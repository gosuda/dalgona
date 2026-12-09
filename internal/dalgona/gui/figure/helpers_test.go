package figure

import (
	"math"
	"strconv"
	"testing"
)

func itoa(n int) string { return strconv.Itoa(n) }

func decodeRaw(t *testing.T, src string) *List {
	t.Helper()
	l, err := DecodeSVG([]byte(src), DecodeOptions{Profile: ProfileSVG, Scale: 1})
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, src)
	}
	if err := l.Validate(); err != nil {
		t.Fatalf("decoded list is invalid: %v", err)
	}
	return l
}

func svgDoc(body string) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="200" height="100">` + body + `</svg>`
}

func opsOf(l *List, kind OpKind) []Op {
	var out []Op
	for _, o := range l.Ops {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func pathBounds(p Path) Rect {
	r := Rect{Min: Point{X: math.MaxFloat32, Y: math.MaxFloat32}, Max: Point{X: -math.MaxFloat32, Y: -math.MaxFloat32}}
	for _, pt := range p.Points {
		r.Min.X, r.Min.Y = min(r.Min.X, pt.X), min(r.Min.Y, pt.Y)
		r.Max.X, r.Max.Y = max(r.Max.X, pt.X), max(r.Max.Y, pt.Y)
	}
	return r
}
