//go:build gui

package composer

import (
	"image"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	choiceRowEstimate = 34
	choiceVisibleRows = 6
)

type listRow struct {
	match     ranker.Match
	offset    int
	primary   string
	secondary string
	reason    string
}

type choiceList struct {
	clicks []widget.Clickable
	list   layout.List
	bar    chrome.Scrollbar
	active int
}

func (c *choiceList) clicked(gtx layout.Context) (int, bool) {
	for i := range c.clicks {
		if c.clicks[i].Clicked(gtx) {
			return i, true
		}
	}
	return 0, false
}

func (c *choiceList) layout(gtx layout.Context, look dockLook, label string, rows []listRow, active int) layout.Dimensions {
	if len(c.clicks) != len(rows) {
		c.clicks = make([]widget.Clickable, len(rows))
	}
	c.list.Axis = layout.Vertical
	if active != c.active {
		c.active = active
		c.list.ScrollTo(active)
	}
	rowH := chrome.Dp(gtx, choiceRowEstimate)
	peekCap := rowH*choiceVisibleRows + rowH/2
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, max(chrome.Dp(gtx, theme.ControlHeight), peekCap))
	return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(label).Add(gtx.Ops)
		return c.bar.LayoutList(gtx, look.palette, &c.list, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
			return access.Scope(gtx, access.Path("suggestions", label), func(gtx layout.Context) layout.Dimensions { return c.row(gtx, look, rows[i], i) })
		})
	})
}

func (c *choiceList) row(gtx layout.Context, look dockLook, r listRow, i int) layout.Dimensions {
	active, p := i == c.active, look.palette
	return c.clicks[i].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(r.primary).Add(gtx.Ops)
		semantic.DescriptionOp(rowDescription(r)).Add(gtx.Ops)
		semantic.SelectedOp(active).Add(gtx.Ops)
		semantic.EnabledOp(r.reason == "").Add(gtx.Ops)
		inset := layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return flow(gtx, theme.Space3,
					func(gtx layout.Context) layout.Dimensions {
						st := small(p.Text)
						st.Face, st.Weight, st.Tracking = platform.CodeFace, theme.WeightStrong, 0
						return look.paintChoice(gtx, st, r.match.Runs(0, r.primary, r.offset))
					},
					func(gtx layout.Context) layout.Dimensions {
						return look.paintChoice(gtx, small(p.Dim), r.match.Runs(1, rowDescription(r), 0))
					},
				)
			})
		})
		size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
		box := image.Rectangle{Max: size}
		switch {
		case active:
			chrome.FillRect(gtx, p.Tone, box)
			chrome.FillRect(gtx, p.Text, image.Rectangle{Max: image.Pt(chrome.Dp(gtx, theme.SelectionBarWidth), size.Y)})
		case r.reason == "" && c.clicks[i].Hovered():
			chrome.RowHover(gtx, p, box, 0, false)
		}
		if r.reason == "" {
			chrome.Cursor(gtx, box, pointer.CursorPointer)
		}
		call.Add(gtx.Ops)
		c.registerChoice(gtx, size, r, i)
		return layout.Dimensions{Size: size}
	})
}

func (c *choiceList) registerChoice(gtx layout.Context, size image.Point, r listRow, i int) {
	n := platform.SemanticNode{ID: platform.NodeID(access.Path(r.primary, r.secondary)), Role: platform.RoleButton, Name: r.primary, Description: r.secondary, Reason: r.reason, Disabled: r.reason != "", Selectable: true, Selected: i == c.active, Action: "select"}
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Click: &c.clicks[i], Scroll: func() { c.list.ScrollTo(i) }})
}

func rowDescription(r listRow) string {
	if r.reason == "" {
		return r.secondary
	}
	return r.secondary + " · " + r.reason
}
