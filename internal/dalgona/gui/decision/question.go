//go:build gui

package decision

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"image"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	giofont "gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type answer struct {
	entry
	picks                      []widget.Clickable
	picked                     []bool
	shown                      shownQuestion
	note                       entry
	optionNotes                []entry
	edit                       widget.Clickable
	skipped, changed, useOther bool
	previewIndex               int
}

type entry struct {
	field                 *editor.Editor
	fieldInput            *platform.EditorInput
	copy                  widget.Clickable
	fault, rejected, last string
}

type shownQuestion struct {
	header, question               string
	labels, descriptions, previews []string
}

func projectQuestion(q rpc.ToolRequestUserInputQuestion) shownQuestion {
	shown := shownQuestion{
		header: textinput.DisplayLine(q.Header), question: textinput.DisplayLine(q.Question),
		descriptions: make([]string, len(q.Options)), previews: make([]string, len(q.Options)),
	}
	labels := make([]string, len(q.Options))
	for j, o := range q.Options {
		labels[j] = o.Label
		shown.descriptions[j] = textinput.DisplayLine(o.Description)
		shown.previews[j] = textinput.DisplayBlock(o.Preview)
	}
	shown.labels = textinput.DistinctLines(labels)
	return shown
}

const secretMask = '•'

func (c *card) prepareAnswers() {
	if c.details.kind != kindQuestion {
		c.ask, c.asked, c.answers = nil, nil, nil
		return
	}
	asked := c.details.questions.Questions
	if reflect.DeepEqual(c.asked, asked) {
		return
	}
	c.asked, c.ask = asked, nil
	if c.details.questions.Structured() {
		c.ask = &askPages{}
	}
	c.answers = make([]answer, len(asked))
	for i, q := range asked {
		c.answers[i].prepare(q)
	}
}

func (a *answer) prepare(q rpc.ToolRequestUserInputQuestion) {
	a.picks = make([]widget.Clickable, len(q.Options))
	a.picked = make([]bool, len(q.Options))
	a.shown = projectQuestion(q)
	if q.Default != nil {
		a.prepareAsk(q)
		return
	}
	a.entry.prepare("", q.IsSecret)
}

func (e *entry) prepare(value string, secret bool) {
	e.last = value
	source := platform.NewEditorInput()
	field, err := editor.New(textinput.Answer, textinput.Draft{Text: value, Selection: textinput.Range{End: len(value)}}, source)
	if err != nil {
		e.fault = rejectionText(err, "")
		return
	}
	if secret {
		field.Mask = secretMask
	}
	e.field, e.fieldInput = field, source
}

func (e *entry) prepareAskField(value string, secret bool) {
	e.prepare(value, secret)
	if e.field != nil {
		e.field.Claim(key.NameTab)
	}
}

func (c *card) updateAnswers(gtx layout.Context, env shell.Env, p pending) {
	c.triggers = c.triggers[:0]
	editable := c.editable(p)
	for i := range c.answers {
		c.answers[i].connect(env)
		c.triggers = c.answers[i].update(gtx, c.asked[i], editable, c.triggers)
	}
}

func (e *entry) connect(env shell.Env) {
	if e.field != nil {
		e.fieldInput.Clipboard, e.fieldInput.Wake = env.Clipboard, env.Wake
	}
}

func (a *answer) update(gtx layout.Context, q rpc.ToolRequestUserInputQuestion, editable bool, triggers []editor.EventKind) []editor.EventKind {
	if a.copy.Clicked(gtx) {
		a.copyRejected(gtx)
	}
	for j := range a.picks {
		if a.picks[j].Clicked(gtx) && editable {
			a.choose(q, j)
		}
	}
	if !editable {
		return triggers
	}
	for a.field != nil {
		ev, ok := a.field.Update(gtx)
		if !ok {
			break
		}
		triggers = a.apply(q, ev, triggers)
	}
	return triggers
}

func (a *answer) apply(q rpc.ToolRequestUserInputQuestion, ev editor.Event, triggers []editor.EventKind) []editor.EventKind {
	switch ev.Kind {
	case editor.Change:
		a.fault, a.rejected = "", ""
		if !q.MultiSelect && a.text() != "" {
			clear(a.picked)
		}
	case editor.Rejected:
		a.rejected = a.field.TakeRejected()
		a.fault = rejectionText(ev.Err, a.rejected)
	case editor.Submit, editor.Cancel:
		triggers = append(triggers, ev.Kind)
	case editor.Key:
	}
	return triggers
}

func (e *entry) text() string {
	if e.field == nil {
		return ""
	}
	return e.field.Draft().Text
}

func (a *answer) drafted() bool {
	return slices.Contains(a.picked, true) || a.text() != "" || a.field != nil && a.field.Composing()
}

func (a *answer) choose(q rpc.ToolRequestUserInputQuestion, option int) {
	if q.MultiSelect {
		a.picked[option] = !a.picked[option]
		return
	}
	if a.text() != "" {
		if err := a.field.SetDraft(textinput.Draft{}); err != nil {
			a.fault = rejectionText(err, "")
			return
		}
	}
	clear(a.picked)
	a.picked[option] = true
}

func (e *entry) copyRejected(gtx layout.Context) {
	if err := platform.WriteText(gtx.Source, e.rejected); err != nil {
		e.fault = err.Error()
	}
}

func rejectionText(err error, candidate string) string {
	if errors.Is(err, editor.ErrComposing) {
		return "Finish or cancel the text composition first."
	}
	reason, ok := errors.AsType[textinput.Reason](err)
	if !ok {
		return err.Error()
	}
	return faultText(reason, utf8.RuneCountInString(candidate))
}

func (c *card) submission() jsontext.Value {
	out := make(map[string]rpc.ToolRequestUserInputAnswer, len(c.asked))
	for i, q := range c.asked {
		a := &c.answers[i]
		list := make([]string, 0, len(q.Options)+1)
		for j, o := range q.Options {
			if a.picked[j] {
				list = append(list, cmp.Or(o.ID, o.Label))
			}
		}
		if typed := a.text(); typed != "" {
			list = append(list, typed)
		}
		out[q.ID] = rpc.ToolRequestUserInputAnswer{Answers: list}
	}
	return answersResult(out)
}

func (c *card) skipping() jsontext.Value {
	out := make(map[string]rpc.ToolRequestUserInputAnswer, len(c.asked))
	for _, q := range c.asked {
		out[q.ID] = rpc.ToolRequestUserInputAnswer{Answers: []string{}}
	}
	return answersResult(out)
}

func correctionTarget(field string) string {
	rest, ok := strings.CutPrefix(field, "answers.")
	at := strings.LastIndex(rest, ".answers[")
	if !ok || at <= 0 || !strings.HasSuffix(rest, "]") {
		return ""
	}
	return rest[:at]
}

func fieldShown(q rpc.ToolRequestUserInputQuestion) bool {
	return q.IsOther || len(q.Options) == 0
}

func (a *answer) problem(q rpc.ToolRequestUserInputQuestion, w *warningNote) string {
	if a.fault != "" {
		return a.fault
	}
	if w != nil && w.question == q.ID {
		return correctionText(w.reason)
	}
	return ""
}

func (a *answer) preview() string {
	for j := len(a.picked) - 1; j >= 0; j-- {
		if a.picked[j] && a.shown.previews[j] != "" {
			return a.shown.previews[j]
		}
	}
	return ""
}

type warningNote struct {
	question string
	reason   string
	message  string
}

func (d *Dock) questionItem(ps paints, f frame, index int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		c := f.card
		q, a := c.asked[index], &c.answers[index]
		editable := c.editable(f.pending)
		problem := a.problem(q, f.warning)
		top := theme.Space4
		if index == 0 {
			top = 0
		}
		return access.Scope(gtx, access.Path("question", q.ID), func(gtx layout.Context) layout.Dimensions {
			return d.questionBody(gtx, ps, q, a, questionLayout{top: top, editable: editable, problem: problem})
		})
	}
}

type questionLayout struct {
	top      theme.Dp
	editable bool
	problem  string
}

func (d *Dock) questionBody(gtx layout.Context, ps paints, q rpc.ToolRequestUserInputQuestion, a *answer, opts questionLayout) layout.Dimensions {
	return layout.Inset{Top: unit.Dp(opts.top)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return column(gtx, theme.Space2,
			func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, ps.shaper, label(ps.palette.Dim), a.shown.header)
			},
			func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, ps.shaper, prose(ps.palette.Text), a.shown.question)
			},
			d.optionList(ps, q, a, opts.editable),
			d.answerField(ps, q, a, opts.editable, opts.problem),
			d.problemLine(ps, &a.entry, q.IsSecret, opts.problem),
			d.previewBlock(ps, a.preview()),
		)
	})
}

type choiceRow struct {
	source      string
	label       string
	about       string
	click       *widget.Clickable
	role        platform.Role
	recommended bool
	picked      bool
	editable    bool
}

func (d *Dock) optionList(ps paints, q rpc.ToolRequestUserInputQuestion, a *answer, editable bool) layout.Widget {
	if len(q.Options) == 0 {
		return nil
	}
	role := platform.RoleRadioButton
	if q.MultiSelect {
		role = platform.RoleCheckBox
	}
	return func(gtx layout.Context) layout.Dimensions {
		rows := make([]layout.Widget, len(q.Options))
		for j, o := range q.Options {
			row := choiceRow{source: o.Label, label: a.shown.labels[j], about: a.shown.descriptions[j], click: &a.picks[j], role: role, picked: a.picked[j], editable: editable}
			rows[j] = func(gtx layout.Context) layout.Dimensions { return d.option(gtx, ps, row) }
		}
		return column(gtx, theme.Space2, rows...)
	}
}

func (d *Dock) option(gtx layout.Context, ps paints, row choiceRow) layout.Dimensions {
	if !row.editable {
		gtx = gtx.Disabled()
	}
	about := row.about
	if row.recommended {
		about = "Recommended. " + about
	}
	return chrome.Clickable(gtx, row.click, ps.palette.Text, chrome.Dp(gtx, theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
		n := platform.SemanticNode{ID: platform.NodeID(access.Path("option", row.source)), Role: row.role, Name: row.label, Description: about, Checked: row.picked, Disabled: !row.editable, Action: "select"}
		n.Add(gtx.Ops)
		dims := d.optionFace(gtx, ps, row)
		access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Click: row.click})
		return dims
	})
}

func (d *Dock) optionFace(gtx layout.Context, ps paints, row choiceRow) layout.Dimensions {
	p := ps.palette
	padB, padI := chrome.Dp(gtx, theme.OptionPaddingBlock), chrome.Dp(gtx, theme.OptionPaddingInline)
	markColumn, gap := chrome.Dp(gtx, theme.OptionMarkColumn), chrome.Dp(gtx, theme.OptionGap)
	width := gtx.Constraints.Max.X
	inner := sized(gtx)
	inner.Constraints.Max.X = max(0, width-2*padI-markColumn-gap)
	textCall, textDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return column(gtx, 0,
			func(gtx layout.Context) layout.Dimensions { return d.choiceLine(gtx, ps, row.label, row.recommended) },
			func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, ps.shaper, small(p.Dim), row.about)
			})
	})
	size := image.Pt(width, max(chrome.Dp(gtx, theme.OptionHeight), textDims.Size.Y+2*padB))
	radius := chrome.Dp(gtx, theme.RadiusTag)
	bounds := image.Rectangle{Max: size}
	if row.picked {
		chrome.FillRRect(gtx, p.Tone, bounds, radius)
		chrome.FillRect(gtx, p.Text, image.Rect(0, radius/2, chrome.Dp(gtx, theme.SelectionBarWidth), size.Y-radius/2))
	} else if row.editable && row.click.Hovered() {
		chrome.RowHover(gtx, p, bounds, radius, false)
	}
	chrome.StrokeRRect(gtx, p.Line, bounds, radius, chrome.Dp(gtx, theme.BorderWidth))
	optionMark(gtx, p, image.Pt(padI+(markColumn-chrome.Dp(gtx, theme.OptionMarkSize))/2, padB+chrome.Dp(gtx, theme.Space1)), row)
	chrome.Place(gtx, image.Pt(padI+markColumn+gap, padB), textCall)
	return layout.Dimensions{Size: size}
}

func (d *Dock) choiceLine(gtx layout.Context, ps paints, choice string, recommended bool) layout.Dimensions {
	st := chrome.TextStyle{
		Face: platform.ProseFace, Weight: theme.WeightTitle, Size: theme.SizeLabel,
		Leading: theme.LeadingOption, Tracking: theme.TrackingBody, Color: ps.palette.Text,
	}
	if !recommended {
		return chrome.PaintText(gtx, ps.shaper, st, choice)
	}
	if gtx.Constraints.Max.X < gtx.Sp(unit.Sp(theme.SizeLabel)*18) {
		return column(gtx, 0, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, ps.shaper, st, choice) }, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, ps.shaper, label(ps.palette.Dim), "Recommended")
		})
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Baseline}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = 0
			return chrome.PaintText(gtx, ps.shaper, st, choice)
		}),
		layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, ps.shaper, label(ps.palette.Dim), "Recommended")
		}),
	)
}

func optionMark(gtx layout.Context, p theme.Palette, at image.Point, row choiceRow) {
	size := chrome.Dp(gtx, theme.OptionMarkSize)
	box := image.Rectangle{Min: at, Max: at.Add(image.Pt(size, size))}
	radius := size / 2
	if row.role == platform.RoleCheckBox {
		radius = chrome.Dp(gtx, theme.RadiusEdit)
	}
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	if !row.picked {
		return
	}
	dot := chrome.Dp(gtx, theme.Space2)
	inset := (size - dot) / 2
	inner := image.Rectangle{Min: at.Add(image.Pt(inset, inset))}
	inner.Max = inner.Min.Add(image.Pt(dot, dot))
	chrome.FillRRect(gtx, p.Text, inner, chrome.InnerRadius(radius, inset))
}

type fieldLook struct {
	hint, name string
	role       platform.Role
}

func fieldLookOf(q rpc.ToolRequestUserInputQuestion, header string) fieldLook {
	look := fieldLook{hint: "Answer", name: "Answer for " + header, role: platform.RoleTextField}
	if len(q.Options) > 0 {
		look.hint, look.name = "Other answer", "Other answer for "+header
	}
	if q.IsSecret {
		look.role = platform.RoleSecureField
	}
	return look
}

func (d *Dock) answerField(ps paints, q rpc.ToolRequestUserInputQuestion, a *answer, editable bool, problem string) layout.Widget {
	if !fieldShown(q) || a.field == nil {
		return nil
	}
	look := fieldLookOf(q, a.shown.header)
	return d.editorField(ps, &a.entry, look, editable, problem)
}

func (d *Dock) editorField(ps paints, a *entry, look fieldLook, editable bool, problem string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := ps.palette
		padI, padB := chrome.Dp(gtx, theme.OptionPaddingInline), chrome.Dp(gtx, theme.Space2)
		width := gtx.Constraints.Max.X
		inner := sized(gtx)
		inner.Constraints.Max.X = max(0, width-2*padI)
		inner.Constraints.Min.X = inner.Constraints.Max.X
		if !editable {
			inner = inner.Disabled()
		}
		call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			return a.field.Layout(gtx, editor.Style{
				Shaper: ps.shaper, Font: giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
				Size: unit.Sp(theme.InputTextSize), Text: chrome.Material(gtx, p.Text), Selection: chrome.Material(gtx, selectionTint(p)),
			})
		})
		size := image.Pt(width, max(chrome.Dp(gtx, theme.FieldActionHeight), dims.Size.Y+2*padB))
		radius := chrome.Dp(gtx, theme.RadiusTag)
		edge := p.Strong
		if problem != "" {
			edge = p.FailedText
		}
		chrome.StrokeRRect(gtx, edge, image.Rectangle{Max: size}, radius, chrome.Dp(gtx, theme.BorderWidth))
		if a.text() == "" && !a.field.Composing() {
			d.fieldHint(gtx, ps, inner, image.Pt(padI, padB), look.hint)
		}
		area := clip.Rect{Min: image.Pt(padI, padB), Max: image.Pt(padI+dims.Size.X, padB+dims.Size.Y)}.Push(gtx.Ops)
		n := platform.SemanticNode{ID: "answer", Role: look.role, Name: look.name, Description: problem, Placeholder: look.hint, Disabled: !editable, Action: "edit"}
		n.Add(gtx.Ops)
		area.Pop()
		chrome.Place(gtx, image.Pt(padI, padB), call)
		if gtx.Focused(a.field.Tag()) {
			chrome.FocusRing(gtx, p.Text, size, radius)
		}
		a.registerField(gtx, size, n)
		return layout.Dimensions{Size: size}
	}
}

func (e *entry) registerField(gtx layout.Context, size image.Point, n platform.SemanticNode) {
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Editor: e.field, Rejected: func(err error) {
		e.rejected = e.field.TakeRejected()
		e.fault = rejectionText(err, e.rejected)
	}})
}

func (d *Dock) fieldHint(gtx layout.Context, ps paints, inner layout.Context, at image.Point, hint string) {
	call, _ := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, ps.shaper, chrome.TextStyle{
			Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.InputTextSize,
			Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: ps.palette.Dim, MaxLines: 1,
		}, hint)
	})
	chrome.Place(gtx, at, call)
}

func (d *Dock) problemLine(ps paints, a *entry, masked bool, problem string) layout.Widget {
	if problem == "" {
		return nil
	}
	notice := announced(ps, small(ps.palette.FailedText), platform.RoleError, problem)
	if a.rejected == "" || masked {
		return notice
	}
	restore := button{click: &a.copy, label: "Copy rejected text", variant: variantSecondary, height: theme.ControlHeight, size: theme.SizeLabel}
	return func(gtx layout.Context) layout.Dimensions {
		return column(gtx, theme.Space2, notice, func(gtx layout.Context) layout.Dimensions { return restore.layout(sized(gtx), ps) })
	}
}

func (d *Dock) previewBlock(ps paints, content string) layout.Widget {
	if content == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		padB, padI := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space3)
		width := gtx.Constraints.Max.X
		inner := sized(gtx)
		inner.Constraints.Max.X = max(0, width-2*padI)
		call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, ps.shaper, mono(ps.palette.Text, theme.SizeCaption), content)
		})
		size := image.Pt(width, dims.Size.Y+2*padB)
		chrome.FillRRect(gtx, ps.palette.Tone, image.Rectangle{Max: size}, chrome.Dp(gtx, theme.RadiusControl))
		chrome.Place(gtx, image.Pt(padI, padB), call)
		return layout.Dimensions{Size: size}
	}
}

func faultText(reason textinput.Reason, scalars int) string {
	switch reason {
	case textinput.TextTooLarge:
		return fmt.Sprintf("This answer has %d characters. Shorten it to %d or fewer.", scalars, textinput.Answer.Limit.Max)
	case textinput.DisallowedControl:
		return "This text has a NUL character. Remove it to continue."
	case textinput.LineBreakNotAllowed:
		return "This field takes one line. Remove the line breaks to continue."
	case textinput.InvalidEncoding, textinput.InvalidOffset:
	}
	return "This text has an incomplete character. Retype the last character."
}

func correctionText(reason string) string {
	switch textinput.Reason(reason) {
	case textinput.TextTooLarge:
		return fmt.Sprintf("dalgona refused this answer because it has more than %d characters. Shorten it and submit again.", textinput.Answer.Limit.Max)
	case textinput.DisallowedControl:
		return "dalgona refused this answer because it has a NUL character. Remove it and submit again."
	case textinput.InvalidEncoding:
		return "dalgona refused this answer because it has an incomplete character. Retype it and submit again."
	case textinput.LineBreakNotAllowed:
		return "dalgona refused this answer because it has a line break. Remove it and submit again."
	case textinput.InvalidOffset:
	}
	return "dalgona refused this answer. Edit it and submit again."
}
