//go:build gui

package shell

import (
	"cmp"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	glyphFolder   = "\U000F0256"
	glyphQueue    = "\U000F051F"
	glyphSandbox  = "\U000F03D7"
	glyphNoBox    = "\U000F002A"
	moonFirst     = 0xE38D
	moonSteps     = 14
	chooseModel   = "Choose a model"
	statusRoute   = "status"
	modelRoute    = "model"
	markBandSize  = 20
	bandItemCount = 8
)

var (
	effortGlyphs   = [...]string{"\U000F0873", "\U000F0875", "\U000F029A", "\U000F0874"}
	approvalGlyphs = map[string]string{"ask": "\U000F0E47", "auto": "\U000F167A", "yolo": "\U000F0238"}
)

type bandID uint8

const (
	bandModel bandID = iota
	bandEffort
	bandApproval
	bandSandbox
	bandFolder
	bandQueue
	bandContext
	bandMark
)

var bandNames = [...]string{"model", "effort", "approval", "sandbox", "folder", "queue", "context", "mark"}

var bandDrops = map[bandID]theme.Dp{
	bandFolder: theme.StatusDropFolderWidth,
	bandQueue:  theme.StatusDropQueueWidth,
	bandEffort: theme.StatusDropEffortWidth,
	bandMark:   theme.StatusDropMarkWidth,
}

type bandItem struct {
	id     bandID
	glyph  string
	label  string
	count  string
	detail string
}

type bandValues struct {
	model    string
	live     bool
	items    []bandItem
	detailOf map[bandID]string
	cwd      string
}

func statusValues(v *state.View, tv *state.ThreadView, queued int) bandValues {
	ep, _ := endpointOf(v, tv.Key.Endpoint)
	hidden := ep.StatusHide
	model := cmp.Or(tv.Model, tv.Thread.Model)
	b := bandValues{model: model, live: tv.Live, cwd: tv.Thread.Cwd, detailOf: map[bandID]string{}}
	b.detailOf[bandModel] = "model " + cmp.Or(model, "default")
	add := func(it bandItem, ok bool) {
		if ok && !slices.Contains(hidden, bandNames[it.id]) {
			b.items = append(b.items, it)
			b.detailOf[it.id] = it.detail
		}
	}
	add(effortItem(ep.Models, model, tv.Effort))
	add(bandItem{id: bandApproval, glyph: cmp.Or(approvalGlyphs[tv.Approval], tv.Approval), label: "Approval " + tv.Approval, detail: "approval " + tv.Approval}, tv.Approval != "")
	add(sandboxItem(tv.Sandbox), tv.Sandbox != "")
	add(folderItem(tv.Thread.Cwd))
	add(bandItem{id: bandQueue, glyph: glyphQueue, label: queueLabel(queued), count: fmt.Sprint(queued), detail: queueLabel(queued)}, queued > 0)
	add(contextItem(tv.Usage))
	add(bandItem{id: bandMark, label: markDescription, detail: "mark dalgona"}, true)
	return b
}

func effortItem(models []rpc.Model, model, effort string) (bandItem, bool) {
	i := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == model || m.Model == model })
	if i < 0 {
		return bandItem{}, false
	}
	levels := models[i].SupportedReasoningEfforts
	effort = cmp.Or(effort, models[i].DefaultReasoningEffort)
	rank := slices.IndexFunc(levels, func(o rpc.ReasoningEffortOption) bool { return o.ReasoningEffort == effort })
	if len(levels) < 2 || rank < 0 {
		return bandItem{}, false
	}
	glyph := effortGlyphs[int(math.Round(float64(rank*3)/float64(len(levels)-1)))]
	return bandItem{id: bandEffort, glyph: glyph, label: "Effort " + effort, detail: "effort " + effort}, true
}

func sandboxItem(mode string) bandItem {
	glyph := glyphSandbox
	if mode == "off" {
		glyph = glyphNoBox
	}
	return bandItem{id: bandSandbox, glyph: glyph, label: "Sandbox " + mode, detail: "sandbox " + mode}
}

func folderItem(cwd string) (bandItem, bool) {
	parts := strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return bandItem{}, false
	}
	folder := parts[len(parts)-1]
	return bandItem{id: bandFolder, glyph: glyphFolder, label: folder, detail: "folder " + cwd}, true
}

func queueLabel(n int) string {
	if n == 1 {
		return "1 follow-up queued"
	}
	return fmt.Sprintf("%d follow-ups queued", n)
}

func contextFraction(u *rpc.ThreadTokenUsage) (float64, bool) {
	if u == nil || u.ModelContextWindow <= 0 {
		return 0, false
	}
	used := u.Last.InputTokens + u.Last.CachedInputTokens + u.Last.CacheWriteInputTokens + u.Last.OutputTokens
	if u.EstimatedContextTokens != nil {
		used = *u.EstimatedContextTokens
	}
	return min(1, max(0, float64(used)/float64(u.ModelContextWindow))), true
}

func contextItem(u *rpc.ThreadTokenUsage) (bandItem, bool) {
	f, ok := contextFraction(u)
	if !ok {
		return bandItem{}, false
	}
	percent := fmt.Sprintf("%d%%", int(math.Round(f*100)))
	step := int(math.Round(f * moonSteps))
	if step < 0 || step > moonSteps {
		return bandItem{}, false
	}
	glyph := string(rune(moonFirst + step))
	return bandItem{id: bandContext, glyph: glyph, label: "Context " + percent + " used", count: percent, detail: "context " + percent + " used"}, true
}

func (b bandValues) details() []string {
	lines := []string{b.detailOf[bandModel]}
	for _, it := range b.items {
		lines = append(lines, it.detail)
	}
	return lines
}

type band struct {
	model    widget.Clickable
	modelTip chrome.Tooltip
	items    [bandItemCount]widget.Clickable
	tips     [bandItemCount]chrome.Tooltip
}

func (b *band) update(gtx layout.Context, values bandValues, open func(string, *widget.Clickable)) {
	if b.model.Clicked(gtx) && values.live {
		open(modelRoute, &b.model)
	}
	for _, it := range values.items {
		if b.items[it.id].Clicked(gtx) {
			open(statusRoute, &b.items[it.id])
		}
	}
}

func (b *band) layout(gtx layout.Context, s *Shell, name theme.Name, values bandValues, compact bool) layout.Dimensions {
	model := func(gtx layout.Context) layout.Dimensions {
		s.focus.drawn(gtx, &b.model)
		return b.modelButton(gtx, s.shaper, name, s.still, values)
	}
	item := func(it bandItem) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			s.focus.drawn(gtx, &b.items[it.id])
			return b.itemWidget(s.shaper, name, it, !compact)(gtx)
		}
	}
	if compact {
		width := gtx.Constraints.Max.X
		widgets := []layout.Widget{model}
		for _, it := range values.items {
			if drop, ok := bandDrops[it.id]; !ok || width > chrome.Dp(gtx, drop) {
				widgets = append(widgets, item(it))
			}
		}
		return wrapRow(gtx, theme.Space3, widgets...)
	}
	rows := [][]layout.Widget{{model}, nil, nil}
	for _, it := range values.items {
		at := 1
		if it.id >= bandContext {
			at = 2
		}
		rows[at] = append(rows[at], item(it))
	}
	return rightRows(gtx, rows)
}

func rightRows(gtx layout.Context, rows [][]layout.Widget) layout.Dimensions {
	width := gtx.Constraints.Max.X
	gap := chrome.Dp(gtx, theme.Space2)
	y := 0
	for _, items := range rows {
		if len(items) == 0 {
			continue
		}
		if y > 0 {
			y += gap
		}
		lineGtx := gtx
		lineGtx.Constraints.Min = image.Point{}
		call, dims := chrome.Record(lineGtx, func(gtx layout.Context) layout.Dimensions { return row(gtx, theme.Space3, items...) })
		chrome.Place(gtx, image.Pt(width-dims.Size.X, y), call)
		y += dims.Size.Y
	}
	return layout.Dimensions{Size: image.Pt(width, y)}
}

func (b *band) modelButton(gtx layout.Context, shaper *text.Shaper, name theme.Name, still bool, values bandValues) layout.Dimensions {
	p := name.Palette()
	label := cmp.Or(values.model, chooseModel)
	return b.modelTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: shaper, Palette: p, Text: "Model: " + label, Hovered: b.model.Hovered(), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return drawButton(gtx, shaper, p, button{click: &b.model, label: label, busy: !values.live, still: still, note: "Model"})
	})
}

func (b *band) itemWidget(shaper *text.Shaper, name theme.Name, it bandItem, alignRight bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := name.Palette()
		click := &b.items[it.id]
		tipText := bandTooltip(it)
		return b.tips[it.id].Layout(gtx, chrome.TooltipSpec{
			Shaper: shaper, Palette: p, Text: tipText, Hovered: click.Hovered(), AlignRight: alignRight,
		}, func(gtx layout.Context) layout.Dimensions {
			return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				semantic.Button.Add(gtx.Ops)
				semantic.LabelOp(it.label).Add(gtx.Ops)
				semantic.DescriptionOp(bandNames[it.id]).Add(gtx.Ops)
				call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
					return bandItemContent(gtx, shaper, name, it)
				})
				box := image.Rectangle{Max: dims.Size}
				chrome.Cursor(gtx, box, pointer.CursorPointer)
				radius := chrome.Dp(gtx, theme.RadiusTag)
				if click.Hovered() {
					chrome.RowHover(gtx, p, box, radius, false)
				}
				call.Add(gtx.Ops)
				access.Add(gtx, box, platform.SemanticNode{ID: platform.NodeID("status-" + bandNames[it.id]), Role: platform.RoleButton, Name: it.label, Description: bandNames[it.id], Action: "activate"}, access.Actions{Click: click})
				if gtx.Focused(click) {
					chrome.FocusRing(gtx, p.Text, dims.Size, radius)
				}
				return dims
			})
		})
	}
}

func bandTooltip(it bandItem) string {
	if it.id == bandFolder && strings.HasPrefix(it.detail, "folder ") {
		return strings.TrimPrefix(it.detail, "folder ")
	}
	return it.label
}

func bandItemContent(gtx layout.Context, shaper *text.Shaper, name theme.Name, it bandItem) layout.Dimensions {
	p := name.Palette()
	if it.id == bandMark {
		return drawMark(gtx, shaper, name, Mark{Size: markBandSize, Decorative: true})
	}
	icon := chrome.TextStyle{Face: platform.IconFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingTight, Color: p.Dim, MaxLines: 1}
	count := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 1}
	parts := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, icon, it.glyph) }}
	if it.count != "" {
		parts = append(parts, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, count, it.count) })
	}
	return row(gtx, theme.Space1, parts...)
}
