//go:build gui

package shell

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"image"
	"math"
	"slices"
	"sync"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"

	"github.com/gosuda/dalgona/assets/brand"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type CandyState uint8

const (
	CandyIntact CandyState = iota
	CandyHairlineCrack
	CandyStampedClean
)

func (c CandyState) String() string {
	switch c {
	case CandyHairlineCrack:
		return "hairline-crack"
	case CandyStampedClean:
		return "stamped-clean"
	case CandyIntact:
	}
	return "intact"
}

const (
	markDescription       = "dalgona: a caramel candy stamped with a crescent moon and the rabbit Gona"
	markSmallBelow        = 24
	candyStrainContextPct = 85
	candyStrainFailLimit  = 3
	candyWordReady        = "Ready"
	candyWordHighContext  = "High context · 85%+"
	candyWordVerified     = "Verified"

	candyCrackOverlay = `<path d="M84.5 23.5L74.8 39.2L79.8 47.4L67.8 60.4L71.8 71.4L62.0 86.2L66.0 98.2" fill="none" stroke="#FFFCF0" stroke-opacity=".45" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/><path d="M83.2 23.0L73.5 38.8L78.5 47.0L66.5 60.0L70.5 71.0L60.8 85.8L64.8 97.8" fill="none" stroke="#9D4310" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/>`
	candyCleanOverlay = `<circle cx="60" cy="59" r="46" fill="none" stroke="#9D4310" stroke-width="2.2"/><path d="M55.2 30.8A29 29 0 0 0 85.6 67.6" fill="none" stroke="#FFFCF0" stroke-opacity=".45" stroke-width="2.6" stroke-linecap="round"/>`
)

type markLists struct {
	large        *figure.List
	hairline     *figure.List
	stampedClean *figure.List
	small        *figure.List
}

func (m markLists) forMark(size theme.Dp, st CandyState) *figure.List {
	if size < markSmallBelow {
		return m.small
	}
	switch st {
	case CandyHairlineCrack:
		return m.hairline
	case CandyStampedClean:
		return m.stampedClean
	case CandyIntact:
	}
	return m.large
}

func extendCandySVG(base []byte, overlay string) []byte {
	return bytes.Replace(base, []byte("</svg>"), []byte(overlay+"</svg>"), 1)
}

var decodeMarks = sync.OnceValues(func() (markLists, error) {
	opts := figure.DecodeOptions{Profile: figure.ProfileSVG}
	large, err := figure.DecodeSVG(brand.Mark, opts)
	if err != nil {
		return markLists{}, err
	}
	hairline, err := figure.DecodeSVG(extendCandySVG(brand.Mark, candyCrackOverlay), opts)
	if err != nil {
		return markLists{}, err
	}
	stampedClean, err := figure.DecodeSVG(extendCandySVG(brand.Mark, candyCleanOverlay), opts)
	if err != nil {
		return markLists{}, err
	}
	small, err := figure.DecodeSVG(brand.MarkSmall, opts)
	return markLists{large: large, hairline: hairline, stampedClean: stampedClean, small: small}, err
})

func CandyStatusFor(tv *state.ThreadView) (CandyState, string) {
	if tv == nil {
		return CandyIntact, candyWordReady
	}
	if frac, ok := contextFraction(tv.Usage); ok && int(math.Round(frac*100)) >= candyStrainContextPct {
		return CandyHairlineCrack, candyWordHighContext
	}
	if fails := consecutiveFailedTurns(tv.Turns); fails >= candyStrainFailLimit {
		return CandyHairlineCrack, fmt.Sprintf("Stuck · %d fails", fails)
	}
	if tv.ActiveTurn == "" && len(tv.Turns) > 0 && turnVerified(tv.Turns[len(tv.Turns)-1]) {
		return CandyStampedClean, candyWordVerified
	}
	return CandyIntact, candyWordReady
}

func consecutiveFailedTurns(turns []state.TurnView) int {
	count := 0
	for i := len(turns) - 1; i >= 0; i-- {
		turn := turns[i]
		if turnCompacted(turn) {
			break
		}
		if turn.Status == rpc.StatusInProgress || turn.Status == "interrupted" {
			continue
		}
		if turnFailed(turn) {
			count++
			continue
		}
		break
	}
	return count
}

func turnCompacted(turn state.TurnView) bool {
	return slices.ContainsFunc(turn.Items, func(it state.ItemView) bool {
		return it.Header.Type == rpc.KindCompaction
	})
}

func turnFailed(turn state.TurnView) bool {
	if turn.Status == rpc.StatusFailed || turn.Error != nil || reviewFailed(turn.Review) {
		return true
	}
	return slices.ContainsFunc(turn.Items, func(it state.ItemView) bool {
		return reviewFailed(it.Review) || commandFailed(it.Header)
	})
}

func turnVerified(turn state.TurnView) bool {
	if turn.Status != rpc.StatusCompleted || turn.Error != nil || turnCompacted(turn) || turnFailed(turn) {
		return false
	}
	if reviewClean(turn.Review) {
		return true
	}
	return slices.ContainsFunc(turn.Items, func(it state.ItemView) bool {
		return reviewClean(it.Review) || commandPassed(it.Header)
	})
}

func reviewFailed(r *state.Review) bool {
	return r != nil && (r.Verdict == "error" || r.Verdict == "flagged")
}

func reviewClean(r *state.Review) bool {
	return r != nil && r.Verdict == "clean"
}

func commandFailed(h rpc.ItemHeader) bool {
	if h.Type != rpc.KindCommand {
		return false
	}
	if metaString(h, "status") == rpc.StatusFailed {
		return true
	}
	code, ok := metaInt(h, "exitCode")
	return ok && code != 0
}

func commandPassed(h rpc.ItemHeader) bool {
	if h.Type != rpc.KindCommand {
		return false
	}
	if metaString(h, "status") != rpc.StatusCompleted {
		return false
	}
	code, ok := metaInt(h, "exitCode")
	return ok && code == 0
}

func metaString(h rpc.ItemHeader, name string) string {
	var text string
	if raw, ok := h.Metadata[name]; ok && json.Unmarshal(raw, &text) == nil {
		return text
	}
	return ""
}

func metaInt(h rpc.ItemHeader, name string) (int64, bool) {
	var code int64
	if raw, ok := h.Metadata[name]; ok && json.Unmarshal(raw, &code) == nil {
		return code, true
	}
	return 0, false
}

type Mark struct {
	Size       theme.Dp
	State      CandyState
	Status     string
	Decorative bool
}

func (m Mark) Layout(gtx layout.Context, env Env) layout.Dimensions {
	return drawMark(gtx, env.Shaper, env.Theme, m, nil)
}

func drawMark(gtx layout.Context, shaper *text.Shaper, name theme.Name, m Mark, slot **figure.Canvas) layout.Dimensions {
	marks, err := decodeMarks()
	size := chrome.Dp(gtx, m.Size)
	call, _ := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		if err != nil {
			st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: name.Palette().AccentText, MaxLines: 1}
			return chrome.PaintText(gtx, shaper, st, "dalgona")
		}
		list := marks.forMark(m.Size, m.State)
		canvas := cachedMarkCanvas(slot, list, shaper)
		canvas.Zoom = float32(m.Size) / list.Width
		return canvas.Layout(gtx)
	})
	box := image.Pt(size, size)
	defer clip.Rect{Max: box}.Push(gtx.Ops).Pop()
	if !m.Decorative {
		semantic.LabelOp(markDescription).Add(gtx.Ops)
		if m.Status != "" {
			semantic.DescriptionOp(m.Status).Add(gtx.Ops)
		}
	}
	call.Add(gtx.Ops)
	return layout.Dimensions{Size: box}
}

func cachedMarkCanvas(slot **figure.Canvas, list *figure.List, shaper *text.Shaper) *figure.Canvas {
	faces := figure.Faces{Sans: platform.ProseFace, Mono: platform.FigureCodeFace}
	if slot != nil && *slot != nil && (*slot).List == list && (*slot).Shaper == shaper {
		return *slot
	}
	c := figure.NewCanvas(list, shaper, faces)
	if slot != nil {
		*slot = c
	}
	return c
}
