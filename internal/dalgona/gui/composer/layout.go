//go:build gui

package composer

import (
	"fmt"
	"image"
	"image/color"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	labelMessage     = "Message"
	labelShell       = "Shell command"
	labelFiles       = "Files"
	labelCommand     = "Commands"
	placeholderMsg   = "Message the agent…"
	placeholderShell = "Run a workspace shell command…"
	helpIdle         = "Enter to send · Shift+Enter for a new line"
	helpRunning      = "Enter to steer · Shift+Enter for a new line · Alt+Enter to queue"
	helpArmed        = "Esc again to interrupt"

	fieldGrowth      = 4
	previewLineLimit = 40
	previewByteLimit = 16 << 10
)

type dockWidgets struct {
	primary      widget.Clickable
	queue        widget.Clickable
	attach       widget.Clickable
	correct      widget.Clickable
	copyRejected widget.Clickable
}

func focusEditor(d *Dock) key.FocusCmd { return key.FocusCmd{Tag: d.editor.Tag()} }

func (d *Dock) handleClicks(gtx layout.Context, env frame) {
	d.queue.update(gtx, d, env)
	d.attach.rows.update(gtx, d, env)
	d.shell.update(gtx, d, env)
	d.selectors.update(gtx, d, env)
	if i, ok := d.palette.rows.clicked(gtx); ok {
		d.palette.active = i
		d.openSelected(env)
	}
	if i, ok := d.files.rows.clicked(gtx); ok {
		d.files.active = i
		d.files.insert(d, env)
		gtx.Execute(focusEditor(d))
	}
	d.actionClicks(gtx, env)
}

func (d *Dock) actionClicks(gtx layout.Context, env frame) {
	if d.ui.primary.Clicked(gtx) {
		if d.primaryIsStop(env) {
			d.interrupt(env)
		} else {
			d.act(env, false)
			gtx.Execute(focusEditor(d))
		}
	}
	if d.ui.queue.Clicked(gtx) {
		d.act(env, true)
		gtx.Execute(focusEditor(d))
	}
	if d.ui.attach.Clicked(gtx) {
		d.pickImages(env)
	}
	if d.ui.correct.Clicked(gtx) {
		env.Open(shell.Route{Panel: "model", Thread: env.Thread})
	}
	if d.ui.copyRejected.Clicked(gtx) {
		d.copyRejected(gtx)
	}
}

func (d *Dock) copyRejected(gtx layout.Context) {
	if d.notice.rejected == "" {
		return
	}
	if err := platform.WriteText(gtx.Source, d.notice.rejected); err != nil {
		d.notice.fail(err.Error())
	}
}

func (d *Dock) pickImages(env frame) {
	if env.Thread != (state.ThreadKey{}) {
		if accepts, known := env.view.AcceptsImages(env.Thread); known && !accepts {
			d.notice.fail(string(errImagesRefused))
			return
		}
	}
	d.attach.pick(d)
}

func (d *Dock) layout(gtx layout.Context, env frame) layout.Dimensions {
	look := dockLook{theme: env.Theme, shaper: env.Shaper, palette: env.Theme.Palette(), point: env.Theme.Point(env.Thread.Thread), still: env.Still}
	parts := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return d.composerCard(gtx, env, look) },
		d.keywordPart(env, look),
		d.textPart(env, d.help(gtx, env), caption(look.palette.Dim)),
		d.noticePart(env, look),
	}
	path := access.Path("composer", string(env.Thread.Endpoint), string(env.Thread.Thread))
	n := platform.SemanticNode{ID: platform.NodeID(path), Role: platform.RoleDocument, Name: "Composer"}
	return access.Group(gtx, n, access.Actions{}, func(gtx layout.Context) layout.Dimensions { return column(gtx, theme.Space2, parts...) })
}

func (d *Dock) composerCard(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	if !env.Modal {
		if popup := d.listPart(env, look); popup != nil {
			d.deferPopupAbove(gtx, popup)
		}
	}
	radius := chrome.Dp(gtx, theme.RadiusField)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.cardBody(gtx, env, look)
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
	bounds := image.Rectangle{Max: size}
	chrome.FillRRect(gtx, look.palette.Surface, bounds, radius)
	call.Add(gtx.Ops)
	edge, stroke := d.cardBorder(gtx, env, look.palette)
	chrome.StrokeRRect(gtx, edge, bounds, radius, stroke)
	if gtx.Focused(d.editor.Tag()) {
		chrome.FocusRing(gtx, look.palette.Text, size, radius)
	}
	return layout.Dimensions{Size: size}
}

func (d *Dock) cardBorder(gtx layout.Context, env frame, p theme.Palette) (color.NRGBA, int) {
	w := chrome.Dp(gtx, theme.BorderWidth)
	switch {
	case d.noticeText(env) != "":
		return p.FailedText, w
	case d.dragOver:
		return p.AccentText, max(w*2, 2)
	}
	return p.Strong, w
}

func (d *Dock) deferPopupAbove(gtx layout.Context, popup layout.Widget) {
	popGtx := gtx
	popGtx.Constraints.Min = image.Point{}
	popCall, popDims := chrome.Record(popGtx, popup)
	gap := chrome.Dp(gtx, theme.Space2)
	rec := op.Record(gtx.Ops)
	chrome.Place(gtx, image.Pt(0, -popDims.Size.Y-gap), popCall)
	op.Defer(gtx.Ops, rec.Stop())
}

func (d *Dock) cardBody(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	hasQueue := len(env.view.FollowUps(d.key)) > 0
	hasShell := len(env.view.ShellRuns(d.key)) > 0
	hasChips := len(d.draft.chips) > 0
	isShell := d.entry().kind == entryShell
	parts := []layout.Widget{
		d.part(hasQueue, func(gtx layout.Context) layout.Dimensions { return d.queue.layout(gtx, d, env, look) }),
		d.part(d.search.open, func(gtx layout.Context) layout.Dimensions { return d.search.layout(gtx, look) }),
		d.part(isShell, func(gtx layout.Context) layout.Dimensions { return d.shellModeHeader(gtx, look) }),
		d.part(hasShell, func(gtx layout.Context) layout.Dimensions {
			return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions { return d.shell.layout(gtx, d, env, look) })
		}),
		d.part(hasChips, func(gtx layout.Context) layout.Dimensions {
			return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions { return d.attach.rows.layout(gtx, d, env, look) })
		}),
		func(gtx layout.Context) layout.Dimensions { return d.editorArea(gtx, env, look) },
		func(gtx layout.Context) layout.Dimensions { return d.cardFooter(gtx, env, look) },
	}
	return column(gtx, 0, parts...)
}

func (d *Dock) cardInset(gtx layout.Context, w layout.Widget) layout.Dimensions {
	return layout.Inset{Top: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, w)
}

func (d *Dock) shellModeHeader(gtx layout.Context, look dockLook) layout.Dimensions {
	title := labelShell
	if d.entry().excludeContext {
		title = "Local shell (excluded from context)"
	}
	return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions {
		st := caption(look.palette.AccentText)
		st.Weight = theme.WeightStrong
		return chrome.PaintText(gtx, look.shaper, st, title)
	})
}

func (d *Dock) editorArea(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	inset := layout.Inset{Top: unit.Dp(theme.Space3), Bottom: unit.Dp(theme.Space1), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.editorView(gtx, env, look)
	})
}

func (d *Dock) cardFooter(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	inset := layout.Inset{Top: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space2)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		left := d.footerLeftWidgets(env, look)
		right := d.footerRightWidgets(env, look)
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				return flow(gtx, theme.Space1, left...)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				return flow(gtx, theme.Space2, right...)
			}),
		)
	})
}

func (d *Dock) footerLeftWidgets(env frame, look dockLook) []layout.Widget {
	var items []layout.Widget
	if d.host.PickImages != nil {
		attach := control{click: &d.ui.attach, label: "Attach image", variant: variantQuiet, reason: d.attachBlock(env), height: theme.TagHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return attach.layout(gtx, look) })
	}
	items = append(items, d.selectors.widgets(env, look)...)
	return items
}

func (d *Dock) footerRightWidgets(env frame, look dockLook) []layout.Widget {
	var items []layout.Widget
	if imagesRefused(env, d.draft.chips) {
		correct := control{click: &d.ui.correct, label: "Change model", describe: string(errImagesRefused), variant: variantSecondary, height: theme.FieldActionHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return correct.layout(gtx, look) })
	}
	if running(env) && d.editor.Draft().Text != exitText {
		queue := control{click: &d.ui.queue, label: "Queue follow-up", describe: "Alt+Enter", variant: variantQuiet, reason: sendBlock(env), height: theme.FieldActionHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return queue.layout(gtx, look) })
	}
	primary := d.primaryControl(env)
	items = append(items, func(gtx layout.Context) layout.Dimensions { return primary.layout(gtx, look) })
	return items
}

func (d *Dock) part(shown bool, w layout.Widget) layout.Widget {
	if !shown {
		return nil
	}
	return w
}

func (d *Dock) keywordPart(env frame, look dockLook) layout.Widget {
	st := caption(look.palette.Dim)
	txt := d.keywordLine(env)
	return func(gtx layout.Context) layout.Dimensions {
		measure := gtx
		measure.Constraints.Min = image.Point{}
		_, line := chrome.Record(measure, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, env.Shaper, st, "Keywords")
		})
		if txt == "" {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, line.Size.Y)}
		}
		dims := chrome.PaintText(gtx, env.Shaper, st, txt)
		dims.Size.Y = max(dims.Size.Y, line.Size.Y)
		return dims
	}
}

func (d *Dock) textPart(env frame, txt string, st chrome.TextStyle) layout.Widget {
	if txt == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, env.Shaper, st, txt) }
}

func (d *Dock) entry() entry { return parseEntry(d.editor.Draft().Text) }

func (d *Dock) label() string {
	if d.entry().kind == entryShell {
		return labelShell
	}
	return labelMessage
}

func (d *Dock) placeholder() string {
	if d.entry().kind == entryShell {
		return placeholderShell
	}
	return placeholderMsg
}

func (d *Dock) help(gtx layout.Context, env frame) string {
	switch {
	case d.editor.Draft().Text == exitText:
		return "Enter to close this window. The daemon keeps running."
	case d.guard.armed(gtx.Now) && running(env):
		return helpArmed
	case d.entry().kind == entryShell:
		if d.entry().excludeContext {
			return fmt.Sprintf("Enter runs the command locally in %s. Output is excluded from agent context.", d.shellRoot(env))
		}
		return fmt.Sprintf("Enter runs the command in %s. It is not sent to the agent.", d.shellRoot(env))
	case running(env):
		return helpRunning
	}
	return helpIdle
}

func (d *Dock) shellRoot(env frame) string {
	runs := env.view.ShellRuns(d.key)
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Root != "" {
			return runs[i].Root
		}
	}
	if fs := env.view.FileSearch(d.key); fs.Root != "" {
		return fs.Root
	}
	if tv, ok := threadOf(env); ok && tv.Thread.Cwd != "" {
		return tv.Thread.Cwd
	}
	return "the thread's runner workspace"
}

func (d *Dock) listPart(env frame, look dockLook) layout.Widget {
	switch {
	case d.palette.open(d):
		return func(gtx layout.Context) layout.Dimensions { return d.paletteView(gtx, env, look) }
	case d.files.requested():
		return func(gtx layout.Context) layout.Dimensions { return d.filesView(gtx, env, look) }
	}
	return nil
}

func (d *Dock) paletteView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	rows := d.paletteRows(env)
	if len(rows) == 0 {
		query, _ := d.palette.current(d)
		return d.popupNoteCard(gtx, look, unknownCommand(query))
	}
	return d.palette.rows.layout(gtx, look, labelCommand, rows, min(d.palette.active, len(rows)-1))
}

func (d *Dock) filesView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	status := d.files.status(env)
	list := func(gtx layout.Context) layout.Dimensions {
		return d.files.rows.layout(gtx, look, d.files.heading(), completionRows(d.files.shown), min(d.files.active, len(d.files.shown)-1))
	}
	note := func(gtx layout.Context) layout.Dimensions {
		return d.popupNoteCard(gtx, look, status)
	}
	switch {
	case len(d.files.shown) == 0:
		return note(gtx)
	case status == "":
		return list(gtx)
	}
	return column(gtx, theme.Space1, list, note)
}

func (d *Dock) popupNoteCard(gtx layout.Context, look dockLook, text string) layout.Dimensions {
	return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, caption(look.palette.Dim), text)
		})
	})
}

func (d *Dock) noticeText(env frame) string {
	if d.notice.text == "" && imagesRefused(env, d.draft.chips) {
		return string(errImagesRefused)
	}
	if tv, ok := threadOf(env); ok && d.notice.text == "" {
		return tv.Warning
	}
	return d.notice.text
}

func (d *Dock) noticePart(env frame, look dockLook) layout.Widget {
	message := d.noticeText(env)
	if message == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		text := func(gtx layout.Context) layout.Dimensions {
			call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, env.Shaper, small(look.palette.FailedText), message)
			})
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
			n := platform.SemanticNode{ID: "validation", Role: platform.RoleError, Name: message, Target: access.ID(gtx, "message")}
			n.Add(gtx.Ops)
			access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{})
			call.Add(gtx.Ops)
			return dims
		}
		if d.notice.rejected == "" {
			return text(gtx)
		}
		copyText := control{click: &d.ui.copyRejected, label: "Copy rejected text", variant: variantSecondary}
		return flow(gtx, theme.Space3, text, func(gtx layout.Context) layout.Dimensions {
			return copyText.layout(gtx, look)
		})
	}
}

func (d *Dock) primaryIsStop(env frame) bool {
	return running(env) && d.entry().kind != entryShell && whitespaceOnly(d.editor.Draft().Text)
}

func (d *Dock) primaryControl(env frame) control {
	c := control{
		click: &d.ui.primary, label: "Send", variant: variantPoint,
		height: theme.FieldActionHeight, radius: chrome.InnerRadiusDp(theme.RadiusField, theme.Space2),
	}
	switch {
	case d.editor.Draft().Text == exitText:
		c.label, c.variant = "Close window", variantSecondary
	case d.entry().kind == entryShell:
		c.label, c.variant = "Run", variantSecondary
		c.reason = d.refuseShellReason(env)
	case d.primaryIsStop(env):
		c.label, c.variant = "Interrupt", variantDestructive
		c.describe = "Interrupt active turn"
	case running(env):
		c.label, c.variant = "Steer", variantSecondary
		c.reason = sendBlock(env)
	default:
		c.reason = sendBlock(env)
	}
	if c.variant == variantPoint && (env.Deciding || env.Modal) {
		c.variant = variantSecondary
	}
	return c
}

func (d *Dock) refuseShellReason(env frame) string {
	if tv, ok := threadOf(env); !ok || tv.Thread.Cwd == "" {
		return noticeShellNone
	}
	return ""
}

func (d *Dock) editorView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	gtx.Constraints.Min.Y = chrome.Dp(gtx, theme.TagHeight)
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, chrome.Dp(gtx, theme.FieldHeight)*fieldGrowth)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.editor.Layout(gtx, editor.Style{
			Shaper:          env.Shaper,
			Font:            giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size:            unit.Sp(theme.InputTextSize),
			Text:            chrome.Material(gtx, look.palette.Text),
			Selection:       chrome.Material(gtx, look.palette.Line),
			Placeholder:     d.placeholder(),
			PlaceholderText: chrome.Material(gtx, look.palette.Dim),
		})
	})
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(d.label()).Add(gtx.Ops)
	semantic.DescriptionOp(d.help(gtx, env)).Add(gtx.Ops)
	event.Op(gtx.Ops, &d.attach.pasteTag)
	call.Add(gtx.Ops)
	d.recordEditor(gtx, dims.Size, env)
	return dims
}

func (d *Dock) recordEditor(gtx layout.Context, size image.Point, env frame) {
	n := platform.SemanticNode{ID: "message", Role: platform.RoleTextField, Name: d.label(), Description: d.help(gtx, env), Placeholder: d.placeholder(), Action: "edit"}
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Editor: d.editor, Rejected: func(err error) { d.notice.fail(rejectionText(err)) }})
}

func (d *Dock) attachBlock(env frame) string {
	if env.Thread == (state.ThreadKey{}) {
		return ""
	}
	if accepts, known := env.view.AcceptsImages(env.Thread); known && !accepts {
		return string(errImagesRefused)
	}
	return ""
}
