package diagram

import (
	"errors"
	"strings"
	"time"
)

const (
	WorkerArgument      = "--diagram-worker"
	SourceLimit         = 16 << 10
	DefaultTimeout      = 2 * time.Second
	MinKittyImageID     = uint32(10000)
	DefaultCacheEntries = 64
	DefaultWorkers      = 2
	DefaultMaxCols      = 80
	DefaultMaxRows      = 24
)

var (
	ErrTooLarge    = errors.New("too large to draw")
	ErrTooWide     = errors.New("diagram exceeds available width")
	ErrUnsupported = errors.New("unsupported diagram kind")
)

type Kind string

const (
	KindMermaid Kind = "mermaid"
	KindD2      Kind = "d2"
	KindSVG     Kind = "svg"
)

func ParseKind(lang string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case string(KindMermaid):
		return KindMermaid, true
	case string(KindD2):
		return KindD2, true
	case string(KindSVG):
		return KindSVG, true
	}
	return "", false
}

func IsKind(lang string) bool {
	_, ok := ParseKind(lang)
	return ok
}

type ImageProto string

const (
	ProtoNone  ImageProto = ""
	ProtoKitty ImageProto = "kitty"
	ProtoIterm ImageProto = "iterm"
)

type Request struct {
	Kind      Kind
	Source    string
	MaxCols   int
	MaxRows   int
	Dark      bool
	Proto     ImageProto
	WantImage bool
}

type Result struct {
	BoxArt      string
	BoxErr      string
	KittyUpload string
	ImageLines  []string
	ImageCols   int
	ImageRows   int
	KittyID     uint32
	ImageErr    string
}

func (r Request) normalized() Request {
	if r.MaxCols <= 0 {
		r.MaxCols = DefaultMaxCols
	}
	if r.MaxRows <= 0 {
		r.MaxRows = DefaultMaxRows
	}
	if r.Proto == ProtoNone {
		r.WantImage = false
	}
	return r
}
