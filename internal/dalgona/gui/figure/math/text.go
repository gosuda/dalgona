package math

import "github.com/gosuda/dalgona/internal/dal/svgrender"

type TextMetrics = svgrender.TextMetrics

type TextFace = svgrender.TextFace

type TextFont = svgrender.TextFont

func NewTextFont(faces ...[]byte) (*TextFont, error) {
	return svgrender.NewTextFont(faces...)
}
