package math

import (
	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

type Point = svgrender.Point

type Segment = svgrender.Segment

func (f *Font) appendOutline(path []Segment, glyph Glyph, origin Point) []Segment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return svgrender.AppendGlyphOutline(path, f.face, font.GID(glyph.ID), Point{X: origin.X + glyph.X, Y: origin.Y + glyph.Y}, glyph.Size/f.upem)
}

func appendRectangle(path []Segment, left, top, right, bottom float32) []Segment {
	return append(path,
		Segment{Op: opentype.SegmentOpMoveTo, Points: [3]Point{{X: left, Y: top}}},
		Segment{Op: opentype.SegmentOpLineTo, Points: [3]Point{{X: right, Y: top}}},
		Segment{Op: opentype.SegmentOpLineTo, Points: [3]Point{{X: right, Y: bottom}}},
		Segment{Op: opentype.SegmentOpLineTo, Points: [3]Point{{X: left, Y: bottom}}},
	)
}

func (r Rule) appendOutline(path []Segment, origin Point) []Segment {
	left, top := origin.X+r.X, origin.Y+r.Y
	return appendRectangle(path, left, top, left+r.Width, top+r.Height)
}

func translate(path []Segment, by Point) {
	for i := range path {
		for j := range path[i].Points {
			path[i].Points[j].X += by.X
			path[i].Points[j].Y += by.Y
		}
	}
}

func (l *Layout) Paths(visit func(path []Segment) error) error {
	var err error
	l.outline(func(path []Segment) bool {
		err = visit(path)
		return err == nil
	})
	return err
}

func (l *Layout) outline(visit func(path []Segment) bool) {
	origin := Point{Y: l.Ascent}
	var path []Segment
	for _, glyph := range l.Glyphs {
		path = l.font.appendOutline(path[:0], glyph, origin)
		if len(path) > 0 && !visit(path) {
			return
		}
	}
	l.outlineRulesAndText(path, visit)
}

func (l *Layout) outlineRulesAndText(path []Segment, visit func(path []Segment) bool) {
	origin := Point{Y: l.Ascent}
	for _, rule := range l.Rules {
		path = rule.appendOutline(path[:0], origin)
		if !visit(path) {
			return
		}
	}
	for _, run := range l.Texts {
		path = l.text.AppendOutline(path[:0], run.Text, run.Size)
		translate(path, Point{X: origin.X + run.X, Y: origin.Y + run.Y})
		if len(path) > 0 && !visit(path) {
			return
		}
	}
}
