package svgrender

const (
	SourceLimit       = 64 << 10
	EngineOutputLimit = 16 << 20
	SVGDepthLimit     = 64
	SVGElementLimit   = 50_000
	StateDepthLimit   = 256
	OperationLimit    = 200_000
	TileSideLimit     = 256
	TileByteLimit     = 256 << 10
	CoordinateLimit   = 1_000_000
	MaxExportPixels   = 32_000_000
	MaxExportBytes    = 256 << 20
)
