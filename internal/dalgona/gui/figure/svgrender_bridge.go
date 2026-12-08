package figure

import (
	"fmt"
	"io"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

type (
	Point         = svgrender.Point
	Rect          = svgrender.Rect
	Affine        = svgrender.Affine
	Verb          = svgrender.Verb
	Path          = svgrender.Path
	Color         = svgrender.Color
	Spread        = svgrender.Spread
	Stop          = svgrender.Stop
	Gradient      = svgrender.Gradient
	Paint         = svgrender.Paint
	Anchor        = svgrender.Anchor
	Baseline      = svgrender.Baseline
	Face          = svgrender.Face
	TextRun       = svgrender.TextRun
	TextChunk     = svgrender.TextChunk
	Tile          = svgrender.Tile
	OpKind        = svgrender.OpKind
	Op            = svgrender.Op
	List          = svgrender.List
	Profile       = svgrender.Profile
	Overlay       = svgrender.Overlay
	DecodeOptions = svgrender.DecodeOptions
	FailureCode   = svgrender.FailureCode
	Span          = svgrender.Span
	Failure       = svgrender.Failure
	TextFaces     = svgrender.TextFaces
)

const (
	VerbMove  = svgrender.VerbMove
	VerbLine  = svgrender.VerbLine
	VerbQuad  = svgrender.VerbQuad
	VerbCube  = svgrender.VerbCube
	VerbClose = svgrender.VerbClose

	SpreadPad     = svgrender.SpreadPad
	SpreadReflect = svgrender.SpreadReflect
	SpreadRepeat  = svgrender.SpreadRepeat

	AnchorStart  = svgrender.AnchorStart
	AnchorMiddle = svgrender.AnchorMiddle
	AnchorEnd    = svgrender.AnchorEnd

	BaselineAlphabetic   = svgrender.BaselineAlphabetic
	BaselineMiddle       = svgrender.BaselineMiddle
	BaselineCentral      = svgrender.BaselineCentral
	BaselineHanging      = svgrender.BaselineHanging
	BaselineTextTop      = svgrender.BaselineTextTop
	BaselineTextBottom   = svgrender.BaselineTextBottom
	BaselineIdeographic  = svgrender.BaselineIdeographic
	BaselineMathematical = svgrender.BaselineMathematical

	FaceSans = svgrender.FaceSans
	FaceMono = svgrender.FaceMono

	OpTransform = svgrender.OpTransform
	OpClip      = svgrender.OpClip
	OpOpacity   = svgrender.OpOpacity
	OpPop       = svgrender.OpPop
	OpFill      = svgrender.OpFill
	OpText      = svgrender.OpText
	OpImage     = svgrender.OpImage

	ProfileSVG     = svgrender.ProfileSVG
	ProfileMermaid = svgrender.ProfileMermaid
	ProfileD2      = svgrender.ProfileD2
	ProfileNomnoml = svgrender.ProfileNomnoml

	FailureInvalid   = svgrender.FailureInvalid
	FailureForbidden = svgrender.FailureForbidden
	FailureLimit     = svgrender.FailureLimit
	FailureTimeout   = svgrender.FailureTimeout
	FailureCancelled = svgrender.FailureCancelled
	FailureEngine    = svgrender.FailureEngine
	FailureProtocol  = svgrender.FailureProtocol
)

func Identity() Affine                                     { return svgrender.Identity() }
func SolidPaint(c Color) Paint                             { return svgrender.SolidPaint(c) }
func FailureOf(err error) *Failure                         { return svgrender.FailureOf(err) }
func DecodeSVG(src []byte, o DecodeOptions) (*List, error) { return svgrender.DecodeSVG(src, o) }
func WriteSVG(w io.Writer, l *List, f *TextFaces) error    { return svgrender.WriteSVG(w, l, f) }

func WritePNG(w io.Writer, l *List, f *TextFaces, scale float32) error {
	return svgrender.WritePNG(w, l, f, scale)
}

func failAt(code FailureCode, span Span, format string, args ...any) *Failure {
	return &Failure{Code: code, Message: fmt.Sprintf(format, args...), Span: span}
}

func fail(code FailureCode, format string, args ...any) *Failure {
	return &Failure{Code: code, Message: fmt.Sprintf(format, args...)}
}
