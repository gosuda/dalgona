package figure

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
	figmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
)

type Fonts struct {
	Math   []byte
	Sans   map[int][]byte
	Mono   map[int][]byte
	Hangul map[int][]byte
}

const regularWeight = 400

func NewTextFaces(f Fonts) (*TextFaces, error) {
	if len(f.Sans) == 0 || len(f.Hangul) == 0 {
		return nil, fmt.Errorf("the figure renderer received no prose or Hangul faces; start it with the bundled fonts")
	}
	if len(f.Mono) == 0 {
		return nil, fmt.Errorf("the figure renderer received no code or Hangul faces; start it with the bundled fonts")
	}
	return svgrender.NewTextFaces(svgrender.Fonts{Sans: f.Sans, Mono: f.Mono, Hangul: f.Hangul})
}

type faceSource func() (*TextFaces, error)

type formulaFaces struct {
	font *figmath.Font
	text *figmath.TextFont
}

type formulaSource func() (formulaFaces, error)

func (f Fonts) sources() (faceSource, formulaSource) {
	faces := faceSource(sync.OnceValues(func() (*TextFaces, error) { return NewTextFaces(f) }))
	formulas := sync.OnceValues(func() (formulaFaces, error) {
		if len(f.Math) == 0 {
			return formulaFaces{}, errors.New("the figure renderer received no math font; start it with the bundled fonts")
		}
		text, err := faces()
		if err != nil {
			return formulaFaces{}, err
		}
		font, err := figmath.ParseFont(f.Math)
		if err != nil {
			return formulaFaces{}, err
		}
		return formulaFaces{font: font, text: text.Face(regularWeight, false)}, nil
	})
	return faces, formulas
}

func (f Fonts) manifest() string {
	h := sha256.New()
	writeFace(h, 0, f.Math)
	for _, family := range [...]map[int][]byte{f.Sans, f.Mono, f.Hangul} {
		h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(family))))
		for _, weight := range slices.Sorted(maps.Keys(family)) {
			writeFace(h, weight, family[weight])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeFace(h hash.Hash, weight int, face []byte) {
	h.Write(append(strconv.AppendInt(nil, int64(weight), 10), ' '))
	h.Write(binary.LittleEndian.AppendUint64(nil, uint64(len(face))))
	h.Write(face)
}
