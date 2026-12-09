//go:build gui

package composer

import (
	"image"
	"slices"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const queueLabel = "Queued follow-ups"

type clickable = widget.Clickable

type followUpQueue struct {
	steer  map[uint64]*clickable
	edit   map[uint64]*clickable
	remove map[uint64]*clickable
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

func followUpSummary(f state.FollowUp) string {
	line := firstLine(f.Text)
	if n := len(f.Attachments); n > 0 {
		line += " · " + strconv.Itoa(n) + " attachments"
	}
	return line
}

func (q *followUpQueue) update(gtx layout.Context, d *Dock, env frame) {
	items := env.view.FollowUps(d.key)
	live := make(map[uint64]bool, len(items))
	active := running(env)
	for _, f := range items {
		live[f.ID] = true
		if c := q.steer[f.ID]; active && c != nil && c.Clicked(gtx) {
			env.Submit(state.RemoveFollowUp{Key: d.key, ID: f.ID})
			env.Submit(state.Steer{Key: d.key, Draft: state.Draft{Text: f.Text, Attachments: slices.Clone(f.Attachments)}})
		}
		if c := q.edit[f.ID]; c != nil && c.Clicked(gtx) {
			env.Submit(state.EditFollowUp{Key: d.key, ID: f.ID})
			d.palette.reopen()
		}
		if c := q.remove[f.ID]; c != nil && c.Clicked(gtx) {
			env.Submit(state.RemoveFollowUp{Key: d.key, ID: f.ID})
		}
	}
	q.prune(live)
}

func (q *followUpQueue) prune(live map[uint64]bool) {
	for id := range q.edit {
		if !live[id] {
			delete(q.steer, id)
			delete(q.edit, id)
			delete(q.remove, id)
		}
	}
}

func (q *followUpQueue) click(m map[uint64]*clickable, id uint64) *clickable {
	c := m[id]
	if c == nil {
		c = new(clickable)
		m[id] = c
	}
	return c
}

func (q *followUpQueue) layout(gtx layout.Context, d *Dock, env frame, look dockLook) layout.Dimensions {
	items := env.view.FollowUps(d.key)
	if len(items) == 0 {
		return layout.Dimensions{}
	}
	rows := make([]layout.Widget, 0, len(items)+1)
	rows = append(rows, func(gtx layout.Context) layout.Dimensions {
		st := caption(look.palette.Dim)
		st.Weight = theme.WeightControl
		return chrome.PaintText(gtx, env.Shaper, st, queueLabel+" · "+strconv.Itoa(len(items)))
	})
	for _, f := range items {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return q.item(gtx, env, look, f)
		})
	}
	padX, padY := unit.Dp(theme.Space4), unit.Dp(theme.Space2)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: padY, Bottom: padY, Left: padX, Right: padX}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return column(gtx, theme.Space1, rows...)
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
	r := chrome.Dp(gtx, theme.RadiusField)
	stack := clip.RRect{Rect: image.Rectangle{Max: size}, NW: r, NE: r}.Push(gtx.Ops)
	paint.Fill(gtx.Ops, look.palette.Tone)
	stack.Pop()
	border := chrome.Dp(gtx, theme.BorderWidth)
	chrome.FillRect(gtx, look.palette.Line, image.Rect(0, max(0, size.Y-border), size.X, size.Y))
	region(gtx, queueLabel, call, layout.Dimensions{Size: size})
	return layout.Dimensions{Size: size}
}

func (q *followUpQueue) item(gtx layout.Context, env frame, look dockLook, f state.FollowUp) layout.Dimensions {
	summary := followUpSummary(f)
	var controls []layout.Widget
	if running(env) {
		steer := control{click: q.click(q.steer, f.ID), label: "Steer now", describe: summary, variant: variantQuiet, height: theme.TagHeight}
		controls = append(controls, func(gtx layout.Context) layout.Dimensions { return steer.layout(gtx, look) })
	}
	edit := control{click: q.click(q.edit, f.ID), label: "Edit", describe: summary, variant: variantQuiet, height: theme.TagHeight}
	remove := control{click: q.click(q.remove, f.ID), label: "Remove", describe: summary, variant: variantQuiet, height: theme.TagHeight}
	controls = append(controls,
		func(gtx layout.Context) layout.Dimensions { return edit.layout(gtx, look) },
		func(gtx layout.Context) layout.Dimensions { return remove.layout(gtx, look) },
	)
	items := append([]layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			st := small(look.palette.Text)
			st.MaxLines = 1
			gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-chrome.Dp(gtx, theme.TagMinWidth)*3)
			return chrome.PaintText(gtx, env.Shaper, st, summary)
		},
	}, controls...)
	return flow(gtx, theme.Space2, items...)
}
