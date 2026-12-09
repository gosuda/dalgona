package figure

import (
	"time"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
	"github.com/gosuda/dalgona/internal/dalgona/gui/clipboardimage"
)

const (
	SourceLimit          = svgrender.SourceLimit
	HighlightSourceLimit = 4 << 20
	EngineOutputLimit    = svgrender.EngineOutputLimit
	GraphNodeLimit       = 1000
	GraphEdgeLimit       = 2000
	SVGDepthLimit        = svgrender.SVGDepthLimit
	SVGElementLimit      = svgrender.SVGElementLimit
	StateDepthLimit      = svgrender.StateDepthLimit
	OperationLimit       = svgrender.OperationLimit
	ResultByteLimit      = 16 << 20
	ReplyFrameLimit      = 1 << 20
	EnvelopeLimit        = 4096
	TileSideLimit        = svgrender.TileSideLimit
	TileByteLimit        = svgrender.TileByteLimit
	QuickJSHeapLimit     = 128 << 20
	QuickJSStackSlots    = 2048
	ChildMemoryLimit     = 512 << 20
	CoordinateLimit      = svgrender.CoordinateLimit
	PendingJobLimit      = 8
	FailureWindowLimit   = 3
	PixelCacheLimit      = 64 << 20
)

func resultByteLimit(kind string) int {
	switch kind {
	case resultImage:
		return PixelCacheLimit
	case resultClipboardImage:
		return clipboardimage.MaxBytes
	}
	return ResultByteLimit
}

const (
	RenderDeadline     = 2 * time.Second
	TerminationGrace   = 250 * time.Millisecond
	MemorySamplePeriod = 50 * time.Millisecond
	FailureWindow      = 60 * time.Second
)
