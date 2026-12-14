//go:build gui

package transcript

import (
	"image"
	"strconv"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	turnRailMaxMarkers    = 24
	turnRailPreviewRunes  = 56
	turnRailStripWidth    = theme.Dp(18)
	turnRailMarkerHeight  = theme.Space4
	turnRailTickRestW     = theme.Dp(6)
	turnRailTickActiveW   = theme.Space3
	turnRailTickRestH     = theme.Dp(2)
	turnRailTickActiveH   = theme.Dp(3)
	turnRailEdgeMargin    = theme.Space1
	turnRailVerticalInset = theme.Space4
)

type turnRail struct {
	markers []railMarker
}

type railMarker struct {
	click widget.Clickable
	tip   chrome.Tooltip
}

type railTurn struct {
	id         string
	index      int
	firstEntry int
	preview    string
}

func (t *Transcript) layoutTurnRail(gtx layout.Context, env shell.Env, p *pane) {
	turns := collectRailTurns(p.order)
	if len(turns) <= 1 {
		return
	}
	size := gtx.Constraints.Max
	stripW := chrome.Dp(gtx, turnRailStripWidth)
	edgeX := chrome.Dp(gtx, turnRailEdgeMargin)
	padY := chrome.Dp(gtx, turnRailVerticalInset)
	availH := size.Y - 2*padY
	stepH := chrome.Dp(gtx, turnRailMarkerHeight)
	if availH < 2*stepH || size.X < 2*stripW {
		return
	}
	activeID := activeRailTurnID(p)
	shown := sampleRailTurns(turns, min(turnRailMaxMarkers, availH/stepH))
	p.rail.ensure(len(shown))
	totalH := len(shown) * stepH
	topY := padY + max(0, (availH-totalH)/2)
	for i, turn := range shown {
		y := topY + i*stepH
		active := turn.id == activeID
		t.paintRailMarker(gtx, env, p, &p.rail.markers[i], railMarkerDraw{
			turn:   turn,
			at:     image.Pt(edgeX, y),
			size:   image.Pt(stripW, stepH),
			active: active,
			above:  y > size.Y/2,
		})
	}
}

type railMarkerDraw struct {
	turn   railTurn
	at     image.Point
	size   image.Point
	active bool
	above  bool
}

func (r *turnRail) ensure(n int) {
	if len(r.markers) < n {
		r.markers = append(r.markers, make([]railMarker, n-len(r.markers))...)
	}
}

func (t *Transcript) paintRailMarker(gtx layout.Context, env shell.Env, p *pane, m *railMarker, d railMarkerDraw) {
	if m.click.Clicked(gtx) {
		jumpToTurn(gtx, p, d.turn.firstEntry)
	}
	mgtx := gtx
	mgtx.Constraints = layout.Exact(d.size)
	name := "Jump to turn " + strconv.Itoa(d.turn.index) + ": " + d.turn.preview
	draw := func(gtx layout.Context) layout.Dimensions {
		return chrome.Clickable(gtx, &m.click, t.palette.Text, chrome.Dp(gtx, theme.RadiusEdit), func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(name).Add(gtx.Ops)
			semantic.SelectedOp(d.active).Add(gtx.Ops)
			t.paintRailTick(gtx, d.size, d.active, m.click.Hovered())
			bounds := image.Rectangle{Max: d.size}
			chrome.Cursor(gtx, bounds, pointer.CursorPointer)
			access.Add(gtx, bounds, platform.SemanticNode{Role: platform.RoleButton, Name: name, Selected: d.active, Action: "activate"}, access.Actions{Click: &m.click})
			return layout.Dimensions{Size: d.size}
		})
	}
	defer op.Offset(d.at).Push(gtx.Ops).Pop()
	m.tip.Layout(mgtx, chrome.TooltipSpec{
		Shaper:  env.Shaper,
		Palette: t.palette,
		Text:    d.turn.preview,
		Hovered: m.click.Hovered(),
		Focused: mgtx.Focused(&m.click),
		Above:   d.above,
	}, draw)
}

func (t *Transcript) paintRailTick(gtx layout.Context, size image.Point, active, hovered bool) {
	w := chrome.Dp(gtx, turnRailTickRestW)
	h := chrome.Dp(gtx, turnRailTickRestH)
	c := t.palette.Line
	switch {
	case active:
		w, h, c = chrome.Dp(gtx, turnRailTickActiveW), chrome.Dp(gtx, turnRailTickActiveH), t.palette.AccentText
	case hovered:
		w, h, c = chrome.Dp(gtx, turnRailTickActiveW), chrome.Dp(gtx, turnRailTickActiveH), t.palette.Strong
	}
	y := max(0, (size.Y-h)/2)
	x := chrome.Dp(gtx, theme.Space1/2)
	chrome.FillRRect(gtx, c, image.Rect(x, y, x+w, y+h), max(1, h/2))
}

func jumpToTurn(gtx layout.Context, p *pane, entry int) {
	if entry < 0 || entry >= p.scope.Len() {
		return
	}
	pos := p.scope.Edge(entry, false)
	row, ok := p.vp.Locate(p.scope, pos)
	if !ok {
		return
	}
	p.vp.ScrollBy(p.vp.RowTop(row) - p.vp.Offset())
	p.pinTop = row == 0
	p.captureAnchor()
	gtx.Execute(op.InvalidateCmd{})
}

func collectRailTurns(order []*row) []railTurn {
	var turns []railTurn
	byID := map[string]int{}
	for i, r := range order {
		if r.synth != synthNone || r.entry.Turn == "" {
			continue
		}
		idx, seen := byID[r.entry.Turn]
		if !seen {
			idx = len(turns)
			byID[r.entry.Turn] = idx
			turns = append(turns, railTurn{id: r.entry.Turn, index: idx + 1, firstEntry: i})
		}
		assignRailPreview(&turns[idx], r)
	}
	for i := range turns {
		if turns[i].preview == "" {
			turns[i].preview = "Turn " + strconv.Itoa(i+1)
		}
	}
	return turns
}

func assignRailPreview(turn *railTurn, r *row) {
	if turn.preview != "" && r.entry.Kind != KindUser {
		return
	}
	if p := railPreviewText(r); p != "" {
		turn.preview = strconv.Itoa(turn.index) + " · " + p
	}
}

func railPreviewText(r *row) string {
	raw := r.sheet.source
	if raw == "" && r.entry.Kind == KindGroup {
		raw = r.sheet.groupSummary
	}
	clean := strings.Join(strings.Fields(raw), " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= turnRailPreviewRunes {
		return textinput.Escaped(clean)
	}
	return textinput.Escaped(string(runes[:turnRailPreviewRunes-1]) + "…")
}

func activeRailTurnID(p *pane) string {
	if len(p.order) == 0 || p.vp.Rows() == 0 {
		return ""
	}
	if p.vp.Following() {
		return lastRealTurnID(p.order)
	}
	rowIdx := p.vp.RowAt(p.vp.Offset())
	if rowIdx < 0 || rowIdx >= p.vp.Rows() {
		return ""
	}
	entry := p.vp.Row(rowIdx).Entry
	if entry >= 0 && entry < len(p.order) && p.order[entry].entry.Turn != "" {
		return p.order[entry].entry.Turn
	}
	return ""
}

func lastRealTurnID(order []*row) string {
	for i := len(order) - 1; i >= 0; i-- {
		if order[i].synth == synthNone && order[i].entry.Turn != "" {
			return order[i].entry.Turn
		}
	}
	return ""
}

func sampleRailTurns(turns []railTurn, limit int) []railTurn {
	if limit <= 0 || len(turns) == 0 {
		return nil
	}
	if len(turns) <= limit {
		return turns
	}
	if limit == 1 {
		return turns[:1]
	}
	out := make([]railTurn, limit)
	last := len(turns) - 1
	for i := range limit {
		idx := i * last / (limit - 1)
		out[i] = turns[idx]
	}
	return out
}
