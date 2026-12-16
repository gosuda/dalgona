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
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	glyphFolder   = "\U000F0256"
	glyphQueue    = "\U000F051F"
	glyphReadOnly = "\U000F0341"
	glyphSandbox  = "\U000F03D7"
	glyphNoBox    = "\U000F002A"
	moonFirst     = 0xE38D
	moonSteps     = 14
	chooseModel   = "Choose a model"
	statusRoute   = "status"
	sandboxRoute  = "sandbox"
	modelRoute    = "model"
	markBandSize  = 24
	bandItemCount = 9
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
	bandStatus
)

var bandNames = [...]string{"model", "effort", "approval", "sandbox", "folder", "queue", "context", "mark", "status"}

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
	candy  CandyState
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
	b := bandValues{model: textinput.Escaped(model), live: tv.Live, cwd: tv.Thread.Cwd, detailOf: map[bandID]string{}}
	b.detailOf[bandModel] = "model " + cmp.Or(b.model, "default")
	add := func(it bandItem, ok bool) {
		if ok && !slices.Contains(hidden, bandNames[it.id]) {
			b.items = append(b.items, it)
			b.detailOf[it.id] = it.detail
		}
	}
	add(effortItem(ep.Models, model, tv.Effort, tv.TurnEffort))
	add(bandItem{id: bandApproval, glyph: cmp.Or(approvalGlyphs[tv.Approval], tv.Approval), label: "Approval " + tv.Approval, detail: "approval " + tv.Approval}, tv.Approval != "")
	outer := tv.OuterSandbox || ep.Capabilities.Sandbox.Reported && ep.Capabilities.Sandbox.OuterSandbox
	add(sandboxItem(tv.EffectiveSandbox, outer), tv.EffectiveSandbox != "")
	add(folderItem(textinput.Escaped(tv.Thread.Cwd)))
	add(bandItem{id: bandQueue, glyph: glyphQueue, label: queueLabel(queued), count: fmt.Sprint(queued), detail: queueLabel(queued)}, queued > 0)
	add(contextItem(tv.Usage))
	candy, candyWord := CandyStatusFor(tv)
	add(bandItem{
		id:     bandMark,
		label:  markDescription,
		count:  candyWord,
		detail: "mark dalgona · " + candy.String() + " · " + candyWord,
		candy:  candy,
	}, true)
	statusItem := bandItem{
		id:     bandStatus,
		label:  "Status " + candyWord,
		count:  candyWord,
		detail: "status " + candy.String() + " · " + candyWord,
		candy:  candy,
	}
	b.items = append(b.items, statusItem)
	b.detailOf[bandStatus] = statusItem.detail
	return b
}

func effortItem(models []rpc.Model, model, effort string, pick *state.TurnEffort) (bandItem, bool) {
	i := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == model || m.Model == model })
	if i < 0 || len(models[i].SupportedReasoningEfforts) < 2 {
		return bandItem{}, false
	}
	label, level := pick.Display(cmp.Or(effort, models[i].DefaultReasoningEffort))
	glyph := effortGlyph(models[i].SupportedReasoningEfforts, level)
	it := bandItem{id: bandEffort, glyph: glyph, label: "Effort " + label, detail: "effort " + label}
	if label != level {
		it.count = label
	}
	return it, glyph != "" || it.count != ""
}

func effortGlyph(levels []rpc.ReasoningEffortOption, level string) string {
	if levels[0].ReasoningEffort == "auto" {
		levels = levels[1:]
	}
	rank := slices.IndexFunc(levels, func(o rpc.ReasoningEffortOption) bool { return o.ReasoningEffort == level })
	if rank < 0 {
		return ""
	}
	return effortGlyphs[int(math.Round(float64(rank*3)/float64(max(1, len(levels)-1))))]
}

func normalizeSandboxMode(mode string) string {
	switch mode {
	case "read-only", "readOnly":
		return "read-only"
	case "workspace-write", "workspaceWrite", "workspace":
		return "workspace-write"
	default:
		return "off"
	}
}

func sandboxItem(mode string, outer bool) bandItem {
	normalized := normalizeSandboxMode(mode)
	glyph := glyphNoBox
	switch normalized {
	case "read-only":
		glyph = glyphReadOnly
	case "workspace-write":
		glyph = glyphSandbox
	}
	item := bandItem{id: bandSandbox, glyph: glyph, label: "Sandbox " + normalized, detail: "sandbox " + normalized}
	if outer {
		item.count = "outer"
		item.label += " · outer sandbox"
		item.detail += " · outer sandbox"
	}
	return item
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
	model        widget.Clickable
	modelTip     chrome.Tooltip
	items        [bandItemCount]widget.Clickable
	tips         [bandItemCount]chrome.Tooltip
	marks        [3]*figure.Canvas
	folderOpen   bool
	folderCopy   widget.Clickable
	folderStatus widget.Clickable
	folderText   widget.Selectable
}

func (b *band) update(gtx layout.Context, s *Shell, values bandValues, open func(string, *widget.Clickable)) {
	if b.model.Clicked(gtx) && values.live {
		b.folderOpen = false
		open(modelRoute, &b.model)
	}
	b.updateFolderPopover(gtx, s, values, open)
	for _, it := range values.items {
		if b.items[it.id].Clicked(gtx) {
			b.clickItem(s, values, it.id, open)
		}
	}
}

func (b *band) updateFolderPopover(gtx layout.Context, s *Shell, values bandValues, open func(string, *widget.Clickable)) {
	if !b.folderOpen {
		return
	}
	if b.folderCopy.Clicked(gtx) && values.cwd != "" {
		b.folderOpen = false
		if err := platform.WriteText(gtx.Source, values.cwd); err == nil {
			s.notices.transient("Copied folder path", gtx.Now)
		} else {
			s.notices.local("Could not copy folder path: "+err.Error(), state.NoticeError)
		}
	}
	if b.folderStatus.Clicked(gtx) {
		b.folderOpen = false
		open(statusRoute, &b.items[bandFolder])
	}
}

func (b *band) clickItem(s *Shell, values bandValues, id bandID, open func(string, *widget.Clickable)) {
	if id == bandFolder && values.cwd != "" {
		b.folderOpen = !b.folderOpen
		s.menu.open, s.apps.open = false, false
		return
	}
	b.folderOpen = false
	open(statusRoute, &b.items[id])
}

func (b *band) layout(gtx layout.Context, s *Shell, name theme.Name, values bandValues, compact bool) layout.Dimensions {
	model := func(gtx layout.Context) layout.Dimensions {
		s.focus.drawn(gtx, &b.model)
		return b.modelButton(gtx, s.shaper, name, s.still, values)
	}
	item := func(it bandItem) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			s.focus.drawn(gtx, &b.items[it.id])
			return b.itemWidget(s, name, values, it, !compact)(gtx)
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
	widgets := make([]layout.Widget, 0, len(values.items)+1)
	widgets = append(widgets, model)
	for _, it := range values.items {
		widgets = append(widgets, item(it))
	}
	return row(gtx, theme.Space3, widgets...)
}

func (b *band) modelButton(gtx layout.Context, shaper *text.Shaper, name theme.Name, still bool, values bandValues) layout.Dimensions {
	p := name.Palette()
	label := cmp.Or(values.model, chooseModel)
	return b.modelTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: shaper, Palette: p, Text: "Model: " + label, Hovered: b.model.Hovered(), Focused: gtx.Focused(&b.model), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return drawButton(gtx, shaper, p, button{click: &b.model, label: label, busy: !values.live, still: still, note: "Model"})
	})
}

func (b *band) itemWidget(s *Shell, name theme.Name, values bandValues, it bandItem, alignRight bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := name.Palette()
		click := &b.items[it.id]
		folderOpen := it.id == bandFolder && b.folderOpen
		hovered := click.Hovered() && !folderOpen
		return b.tips[it.id].Layout(gtx, chrome.TooltipSpec{
			Shaper: s.shaper, Palette: p, Text: bandTooltip(it), Hovered: hovered, Focused: !folderOpen && gtx.Focused(click), AlignRight: alignRight,
		}, func(gtx layout.Context) layout.Dimensions {
			dims := b.layoutBandButton(gtx, s.shaper, name, it, folderOpen)
			if folderOpen && !s.anyModal() && values.cwd != "" {
				b.deferFolderPopover(gtx, s, name, textinput.Escaped(values.cwd), dims.Size)
			}
			return dims
		})
	}
}

func (b *band) layoutBandButton(gtx layout.Context, shaper *text.Shaper, name theme.Name, it bandItem, active bool) layout.Dimensions {
	p := name.Palette()
	click := &b.items[it.id]
	radius := chrome.Dp(gtx, theme.RadiusTag)
	return chrome.Clickable(gtx, click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(it.label).Add(gtx.Ops)
		desc := bandItemDescription(it)
		semantic.DescriptionOp(desc).Add(gtx.Ops)
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return b.itemContent(gtx, shaper, name, it)
		})
		box := image.Rectangle{Max: dims.Size}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		if click.Hovered() || active {
			chrome.RowHover(gtx, p, box, radius, false)
		}
		call.Add(gtx.Ops)
		access.Add(gtx, box, platform.SemanticNode{ID: platform.NodeID("status-" + bandNames[it.id]), Role: platform.RoleButton, Name: it.label, Description: desc, Action: "activate"}, access.Actions{Click: click})
		return dims
	})
}

func (b *band) deferFolderPopover(gtx layout.Context, s *Shell, name theme.Name, cwd string, anchor image.Point) {
	p := name.Palette()
	pad := chrome.Dp(gtx, theme.Space3)
	maxW := chrome.Dp(gtx, theme.FolderPopoverWidth)
	if b.folderText.Text() != cwd {
		b.folderText.SetText(cwd)
	}
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW-2*pad), gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.Dim}
				return chrome.DrawText(gtx, s.shaper, st, "WORKSPACE FOLDER")
			}),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return labelled(gtx, "Working directory "+cwd, func(gtx layout.Context) layout.Dimensions {
					return b.folderText.Layout(gtx, s.shaper, font(platform.CodeFace, theme.WeightText), unit.Sp(theme.SizeSmall), chrome.Material(gtx, p.Text), chrome.Material(gtx, p.Tone))
				})
			}),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return row(gtx, theme.Space2,
					func(gtx layout.Context) layout.Dimensions {
						return s.control(gtx, p, button{click: &b.folderCopy, label: "Copy path", variant: secondary})
					},
					func(gtx layout.Context) layout.Dimensions {
						return s.control(gtx, p, button{click: &b.folderStatus, label: "Status details", variant: quiet})
					},
				)
			}),
		)
	})
	size := dims.Size.Add(image.Pt(2*pad, 2*pad))
	x := min(0, anchor.X-size.X)
	y := anchor.Y + chrome.Dp(gtx, theme.Space1)
	macro := op.Record(gtx.Ops)
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	chrome.PaintCard(gtx, name, image.Rectangle{Max: size}, chrome.Dp(gtx, theme.RadiusCard))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	off.Pop()
	op.Defer(gtx.Ops, macro.Stop())
}

func bandTooltip(it bandItem) string {
	if it.id == bandFolder && strings.HasPrefix(it.detail, "folder ") {
		return strings.TrimPrefix(it.detail, "folder ")
	}
	if it.id == bandMark && it.count != "" {
		return it.count + " · " + it.label
	}
	return it.label
}

func bandItemDescription(it bandItem) string {
	if (it.id == bandMark || it.id == bandStatus) && it.count != "" {
		return bandNames[it.id] + " · " + it.candy.String() + " · " + it.count
	}
	return bandNames[it.id]
}

func statusWordStyle(p theme.Palette, c CandyState) chrome.TextStyle {
	ink := p.Dim
	switch c {
	case CandyHairlineCrack:
		ink = p.WarningText
	case CandyStampedClean:
		ink = p.AddedText
	case CandyIntact:
	}
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: ink, MaxLines: 1}
}

func (b *band) itemContent(gtx layout.Context, shaper *text.Shaper, name theme.Name, it bandItem) layout.Dimensions {
	p := name.Palette()
	switch it.id {
	case bandMark:
		return drawMark(gtx, shaper, name, Mark{Size: markBandSize, State: it.candy, Decorative: true}, &b.marks[it.candy])
	case bandStatus:
		return chrome.PaintText(gtx, shaper, statusWordStyle(p, it.candy), it.count)
	case bandModel, bandEffort, bandApproval, bandSandbox, bandFolder, bandQueue, bandContext:
	}
	icon := chrome.TextStyle{Face: platform.IconFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingTight, Color: p.Dim, MaxLines: 1}
	count := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 1}
	if it.id == bandEffort && it.count != "" {
		return autoEffortContent(gtx, shaper, it, icon, count)
	}
	parts := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, icon, it.glyph) }}
	if it.count != "" {
		parts = append(parts, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, count, it.count) })
	}
	return row(gtx, theme.Space1, parts...)
}

func autoEffortContent(gtx layout.Context, shaper *text.Shaper, it bandItem, icon, count chrome.TextStyle) layout.Dimensions {
	return row(gtx, theme.Space1, func(gtx layout.Context) layout.Dimensions {
		width := gtx.Sp(unit.Sp(icon.Size))
		gtx.Constraints.Min.X = min(width, gtx.Constraints.Max.X)
		if it.glyph == "" {
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}
		return chrome.PaintText(gtx, shaper, icon, it.glyph)
	}, func(gtx layout.Context) layout.Dimensions {
		_, budget := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, shaper, count, "auto · medium")
		})
		gtx.Constraints.Min.X = budget.Size.X
		return chrome.PaintText(gtx, shaper, count, it.count)
	})
}
