package figure

import (
	"cmp"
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

	figmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
)

type Fonts struct {
	Math   []byte
	Sans   map[int][]byte
	Mono   map[int][]byte
	Hangul map[int][]byte
}

const (
	lightestWeight = 100
	heaviestWeight = 900
	weightStep     = 100
	regularWeight  = 400
)

type faceChain struct {
	weights  []int
	fallback []int
	fonts    map[[2]int]*figmath.TextFont
}

type TextFaces struct {
	sans faceChain
	mono faceChain
}

func NewTextFaces(f Fonts) (*TextFaces, error) {
	sans, err := newFaceChain("prose", f.Sans, f.Hangul)
	if err != nil {
		return nil, err
	}
	mono, err := newFaceChain("code", f.Mono, f.Hangul)
	if err != nil {
		return nil, err
	}
	return &TextFaces{sans: sans, mono: mono}, nil
}

func newFaceChain(role string, primary, hangul map[int][]byte) (faceChain, error) {
	if len(primary) == 0 || len(hangul) == 0 {
		return faceChain{}, fmt.Errorf("the figure renderer received no %s or Hangul faces; start it with the bundled fonts", role)
	}
	c := faceChain{weights: slices.Sorted(maps.Keys(primary)), fallback: slices.Sorted(maps.Keys(hangul)), fonts: map[[2]int]*figmath.TextFont{}}
	for weight := lightestWeight; weight <= heaviestWeight; weight += weightStep {
		key := c.key(weight)
		if c.fonts[key] != nil {
			continue
		}
		font, err := figmath.NewTextFont(primary[key[0]], hangul[key[1]])
		if err != nil {
			return faceChain{}, fmt.Errorf("read the %s figure faces at weight %d: %w", role, weight, err)
		}
		c.fonts[key] = font
	}
	return c, nil
}

func (c faceChain) key(weight int) [2]int {
	return [2]int{matchWeight(c.weights, weight), matchWeight(c.fallback, weight)}
}

func matchWeight(have []int, want int) int {
	i, found := slices.BinarySearch(have, want)
	if found {
		return want
	}
	var lighter, heavier int
	if i > 0 {
		lighter = have[i-1]
	}
	if i < len(have) {
		heavier = have[i]
	}
	switch {
	case want < 400:
		return cmp.Or(lighter, heavier)
	case want <= 500 && heavier != 0 && heavier <= 500:
		return heavier
	case want <= 500:
		return cmp.Or(lighter, heavier)
	}
	return cmp.Or(heavier, lighter)
}

func (t *TextFaces) Face(weight int, mono bool) *figmath.TextFont {
	c := t.sans
	if mono {
		c = t.mono
	}
	return c.fonts[c.key(drawnWeight(weight))]
}

func drawnWeight(weight int) int {
	if weight < lightestWeight || weight > heaviestWeight || weight%weightStep != 0 {
		return regularWeight
	}
	return weight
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
