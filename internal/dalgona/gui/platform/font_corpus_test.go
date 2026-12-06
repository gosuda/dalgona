//go:build gui

package platform

import (
	"slices"
	"testing"

	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type corpusDraw uint8

const (
	drawnByCatalog corpusDraw = iota
	drawnAsFallbackBox
	drawnEitherWay
)

type corpusCluster struct {
	source string
	runes  int
	draw   corpusDraw
}

var fallbackCorpus = map[string][]corpusCluster{
	"rare supplementary CJK": {
		{"a", 1, drawnByCatalog}, {"\U00030000", 1, drawnAsFallbackBox}, {"\U0002A6DF", 1, drawnAsFallbackBox}, {"b", 1, drawnByCatalog},
	},
	"ideographic variation sequence": {
		{"\u845B\U000E0100", 2, drawnAsFallbackBox}, {"x", 1, drawnByCatalog},
	},
	"emoji variation sequence": {
		{"\u2764\uFE0F", 2, drawnAsFallbackBox}, {"x", 1, drawnByCatalog},
	},
	"private-use scalars": {
		{"a", 1, drawnByCatalog}, {"\uE000", 1, drawnEitherWay}, {"\U0010FFFD", 1, drawnAsFallbackBox}, {"b", 1, drawnByCatalog},
	},
	"noncharacters": {
		{"a", 1, drawnByCatalog}, {"\uFFFE", 1, drawnAsFallbackBox}, {"\uFDD0", 1, drawnAsFallbackBox}, {"\U0001FFFF", 1, drawnAsFallbackBox}, {"b", 1, drawnByCatalog},
	},
	"combining sequence": {
		{"e\u0301", 2, drawnByCatalog}, {"x", 1, drawnByCatalog},
	},
	"conjoining Hangul jamo": {
		{"\uD55C", 1, drawnByCatalog}, {"\u1100\u1161\u11A8", 3, drawnEitherWay}, {"x", 1, drawnByCatalog},
	},
	"emoji modifier": {
		{"x", 1, drawnByCatalog}, {"\U0001F44D\U0001F3FD", 2, drawnAsFallbackBox}, {"y", 1, drawnByCatalog},
	},
	"regional-indicator flag": {
		{"x", 1, drawnByCatalog}, {"\U0001F1F0\U0001F1F7", 2, drawnAsFallbackBox}, {"y", 1, drawnByCatalog},
	},
	"joined emoji": {
		{"x", 1, drawnByCatalog}, {"\U0001F468\u200D\U0001F469\u200D\U0001F467", 5, drawnAsFallbackBox}, {"y", 1, drawnByCatalog},
	},
	"mixed text": {
		{"\u00E9", 1, drawnByCatalog},
		{"\uAC00", 1, drawnByCatalog},
		{"\U00020000", 1, drawnAsFallbackBox},
		{"\U0001F600", 1, drawnAsFallbackBox},
		{"\u304B", 1, drawnByCatalog},
		{"z", 1, drawnByCatalog},
	},
}

func glyphClusters(glyphs []text.Glyph) [][]text.Glyph {
	var clusters [][]text.Glyph
	start := 0
	for i, g := range glyphs {
		if g.Flags&text.FlagClusterBreak != 0 {
			clusters = append(clusters, glyphs[start:i+1])
			start = i + 1
		}
	}
	if start < len(glyphs) {
		clusters = append(clusters, glyphs[start:])
	}
	return clusters
}

func visibleGlyphs(cluster []text.Glyph) []text.GlyphID {
	var ids []text.GlyphID
	for _, g := range cluster {
		if g.Advance > 0 && g.Bounds.Min.X < g.Bounds.Max.X && g.Bounds.Min.Y < g.Bounds.Max.Y {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

func TestPackagedCatalogKeepsEachCorpusClusterWholeAndVisible(t *testing.T) {
	s := bundledShaper(t)
	boxGlyphs := shapeGlyphs(s, ProseFace, theme.WeightText, "\U0010FFFF")
	if len(boxGlyphs) != 1 || len(visibleGlyphs(boxGlyphs)) != 1 {
		t.Fatalf("the noncharacter U+10FFFF shapes as %d glyphs with %d visible, want one visible fallback box", len(boxGlyphs), len(visibleGlyphs(boxGlyphs)))
	}
	shaping := corpusShaping{shaper: s, box: boxGlyphs[0].ID}
	for name, want := range fallbackCorpus {
		source := ""
		for _, c := range want {
			source += c.source
		}
		got := glyphClusters(shapeGlyphs(s, ProseFace, theme.WeightText, source))
		if len(got) != len(want) {
			t.Errorf("%s: %+q shapes as %d clusters, want %d", name, source, len(got), len(want))
			continue
		}
		for i, c := range want {
			shaping.checkCluster(t, name, c, got[i])
		}
		if again := glyphClusters(shapeGlyphs(s, ProseFace, theme.WeightText, source)); !slices.EqualFunc(got, again, func(a, b []text.Glyph) bool {
			return slices.Equal(glyphIDs(a), glyphIDs(b))
		}) {
			t.Errorf("%s: a second layout of %+q chose other glyphs", name, source)
		}
	}
}

type corpusShaping struct {
	shaper *text.Shaper
	box    text.GlyphID
}

func (c corpusShaping) checkCluster(t *testing.T, name string, want corpusCluster, got []text.Glyph) {
	t.Helper()
	s, box := c.shaper, c.box
	if runes := int(got[len(got)-1].Runes); runes != want.runes {
		t.Errorf("%s: cluster %+q covers %d source runes, want %d", name, want.source, runes, want.runes)
	}
	visible := visibleGlyphs(got)
	if len(visible) == 0 {
		t.Errorf("%s: cluster %+q draws nothing", name, want.source)
		return
	}
	boxes := slices.Contains(visible, box)
	switch {
	case want.draw == drawnByCatalog && boxes:
		t.Errorf("%s: cluster %+q draws the fallback box, but the packaged catalog has its glyphs", name, want.source)
	case want.draw == drawnAsFallbackBox && slices.ContainsFunc(visible, func(id text.GlyphID) bool { return id != box }):
		t.Errorf("%s: unsupported cluster %+q draws a glyph other than the one fallback box", name, want.source)
	case want.draw == drawnByCatalog:
		alone := glyphIDs(shapeGlyphs(s, ProseFace, theme.WeightText, want.source))
		if !slices.Equal(glyphIDs(got), alone) {
			t.Errorf("%s: cluster %+q draws other glyphs next to an unsupported cluster than alone", name, want.source)
		}
	}
}
