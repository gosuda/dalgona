//go:build gui

package composer

import (
	"image"
	"iter"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func (look dockLook) paintChoice(gtx layout.Context, style chrome.TextStyle, runs iter.Seq2[string, bool]) layout.Dimensions {
	var at image.Point
	width, height := 0, 0
	for part, matched := range runs {
		st := style
		if matched {
			st.Color, st.Weight = look.palette.AccentText, theme.WeightStrong
		}
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, st, part)
		})
		if at.X+dims.Size.X > gtx.Constraints.Max.X {
			at, height = image.Pt(0, at.Y+height), 0
		}
		chrome.Place(gtx, at, call)
		if matched {
			y := at.Y + dims.Size.Y - dims.Baseline + chrome.Dp(gtx, theme.Space1)/2
			chrome.FillRect(gtx, st.Color, image.Rect(at.X, y, at.X+dims.Size.X, y+1))
		}
		at.X += dims.Size.X
		width, height = max(width, at.X), max(height, dims.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(width, at.Y+height)}
}
