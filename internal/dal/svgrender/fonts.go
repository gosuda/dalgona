package svgrender

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
)

type Fonts struct {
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
	fonts    map[[2]int]*TextFont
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
	if len(primary) == 0 {
		return faceChain{}, fmt.Errorf("svg renderer received no %s faces; pass the font bytes", role)
	}
	c := faceChain{
		weights:  slices.Sorted(maps.Keys(primary)),
		fallback: slices.Sorted(maps.Keys(hangul)),
		fonts:    map[[2]int]*TextFont{},
	}
	for weight := lightestWeight; weight <= heaviestWeight; weight += weightStep {
		key := c.key(weight)
		if c.fonts[key] != nil {
			continue
		}
		font, err := buildChainFont(primary[key[0]], hangul[key[1]], len(hangul) > 0)
		if err != nil {
			return faceChain{}, fmt.Errorf("read the %s svg faces at weight %d: %w", role, weight, err)
		}
		c.fonts[key] = font
	}
	return c, nil
}

func buildChainFont(primary, fallbackFace []byte, hasFallback bool) (*TextFont, error) {
	if hasFallback {
		return NewTextFont(primary, fallbackFace)
	}
	return NewTextFont(primary)
}

func (c faceChain) key(weight int) [2]int {
	if len(c.fallback) == 0 {
		return [2]int{matchWeight(c.weights, weight), 0}
	}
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

func (t *TextFaces) Face(weight int, mono bool) *TextFont {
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
