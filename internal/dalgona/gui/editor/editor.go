//go:build gui

package editor

import (
	"errors"
	"image"
	"slices"
	"strings"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Input interface {
	Drain(src input.Source, tag event.Tag, filters []event.Filter, initial editinput.State, yield func(event.Event) editinput.State)
	RequestPaste(src input.Source, tag event.Tag, target editinput.Target)
	PollPaste(target editinput.Target) (editinput.Paste, bool)
}

type EventKind uint8

const (
	Change EventKind = iota + 1
	Submit
	Cancel
	Key
	Rejected
)

type Event struct {
	Kind      EventKind
	Name      key.Name
	Modifiers key.Modifiers
	Err       error
}

type Style struct {
	Shaper          *text.Shaper
	Font            font.Font
	Size            unit.Sp
	Text            op.CallOp
	Selection       op.CallOp
	Placeholder     string
	PlaceholderText op.CallOp
}

const anyKeyModifier = key.ModCtrl | key.ModCommand | key.ModShift | key.ModAlt | key.ModSuper

const (
	editorUndoSteps = 1000
	editorUndoBytes = 32 << 20
)

var noRuneRange = key.Range{Start: -1, End: -1}

var imeOwnedKeys = []key.Name{
	key.NameDeleteBackward, key.NameDeleteForward, key.NameHome, key.NameEnd, key.NamePageUp, key.NamePageDown,
	key.NameLeftArrow, key.NameRightArrow, key.NameUpArrow, key.NameDownArrow, key.NameTab,
	"A", "C", "V", "X", "Z",
}

type Editor struct {
	Mask   rune
	source Input

	widget       widget.Editor
	policy       textinput.Policy
	composer     *Composer
	view         string
	selection    key.Range
	composition  key.Range
	published    textinput.Draft
	revision     uint64
	compositions uint64
	rejected     string
	history      []transaction
	applied      int
	historyBytes int
	widgetEdits  int
	widgetBytes  int
	claimed      []key.Name
	pending      []Event
	snippet      key.Range
	sentSnippet  key.Snippet
	snippetStale bool
	regions      []widget.Region
	filters      []event.Filter
}

type transaction struct {
	at       int
	removed  string
	inserted string
	before   textinput.Range
	after    textinput.Range
}

func New(policy textinput.Policy, draft textinput.Draft, source Input) (*Editor, error) {
	composer, err := NewComposer(policy, draft)
	if err != nil {
		return nil, err
	}
	e := &Editor{source: source, policy: policy, composer: composer, published: draft, composition: noRuneRange}
	e.widget.SingleLine = policy.Lines == textinput.SingleLine
	e.showCanonical()
	return e, nil
}

func (e *Editor) Tag() event.Tag { return &e.widget }

func (e *Editor) Composing() bool { return e.composer.Composing() }

func (e *Editor) Draft() textinput.Draft { return e.composer.Draft() }

func (e *Editor) Revision() uint64 { return e.revision }

func (e *Editor) Composition() uint64 { return e.compositions }

func (e *Editor) TakeRejected() string {
	candidate := e.rejected
	e.rejected = ""
	return candidate
}

func (e *Editor) Claim(names ...key.Name) {
	e.claimed = append(e.claimed[:0], names...)
}

func (e *Editor) Select(r textinput.Range) error {
	if err := e.composer.Select(r); err != nil {
		return err
	}
	e.showCanonical()
	e.publish()
	return nil
}

func (e *Editor) Replace(r textinput.Range, candidate string) error {
	if e.composer.Composing() {
		return ErrComposing
	}
	before := e.composer.Draft()
	if err := e.composer.Select(r); err != nil {
		return err
	}
	if err := e.composer.Replace(candidate); err != nil {
		e.composer.TakeRejected()
		e.rejected = candidate
		return errors.Join(err, e.composer.Select(before.Selection))
	}
	e.record(before, e.composer.Draft())
	e.showCanonical()
	e.publish()
	return nil
}

func (e *Editor) SetDraft(d textinput.Draft) error {
	if e.composer.Composing() {
		return ErrComposing
	}
	revision := e.revision
	if err := e.adopt(d); err != nil {
		return err
	}
	if e.revision == revision {
		e.revision++
	}
	clear(e.history)
	e.history, e.applied, e.historyBytes = e.history[:0], 0, 0
	return nil
}

func (e *Editor) Update(gtx layout.Context) (Event, bool) {
	if len(e.pending) == 0 {
		e.process(gtx)
	}
	if len(e.pending) == 0 {
		return Event{}, false
	}
	ev := e.pending[0]
	e.pending = e.pending[:copy(e.pending, e.pending[1:])]
	return ev, true
}

func (e *Editor) Layout(gtx layout.Context, style Style) layout.Dimensions {
	e.process(gtx)
	macro := op.Record(gtx.Ops)
	dims := e.widget.Layout(gtx, style.Shaper, style.Font, style.Size, style.Text, style.Selection)
	editorCall := macro.Stop()
	visible := image.Rectangle{Max: dims.Size}
	if !visible.Empty() {
		stack := clip.Rect(visible).Push(gtx.Ops)
		pointer.CursorText.Add(gtx.Ops)
		stack.Pop()
	}
	e.paintPlaceholder(gtx, style, visible)
	editorCall.Add(gtx.Ops)
	if gtx.Focused(e.Tag()) {
		e.publishSelection(gtx, visible)
		e.publishSnippet(gtx)
	}
	e.paintComposition(gtx, style.Text, visible)
	return dims
}

func (e *Editor) showsPlaceholder(placeholder string) bool {
	return placeholder != "" && e.view == "" && !e.composer.Composing()
}

func (e *Editor) paintPlaceholder(gtx layout.Context, style Style, visible image.Rectangle) {
	if !e.showsPlaceholder(style.Placeholder) || visible.Empty() {
		return
	}
	material := style.PlaceholderText
	if material == (op.CallOp{}) {
		material = style.Text
	}
	maxLines := 0
	if e.widget.SingleLine {
		maxLines = 1
	}
	stack := clip.Rect(visible).Push(gtx.Ops)
	child := gtx
	child.Constraints = layout.Constraints{Max: visible.Max}
	widget.Label{MaxLines: maxLines}.Layout(child, style.Shaper, style.Font, style.Size, style.Placeholder, material)
	stack.Pop()
}

func (e *Editor) target() editinput.Target {
	return editinput.Target{Revision: e.revision, Composition: e.compositions, Composing: e.Composing()}
}

func (e *Editor) inputState() editinput.State {
	return editinput.State{
		Target: e.target(), Draft: e.Draft(), Shown: e.view,
		Selection: e.selection, Mark: e.composition,
	}
}

func (e *Editor) process(gtx layout.Context) {
	e.widget.Mask = e.Mask
	e.source.Drain(gtx.Source, e.Tag(), e.keyFilters(), e.inputState(), func(ev event.Event) editinput.State {
		e.handle(gtx.Source, ev)
		return e.inputState()
	})
	if e.Composing() {
		e.swallow(gtx)
	}
	e.runWidget(gtx)
	if paste, ok := e.source.PollPaste(e.target()); ok {
		e.paste(paste)
	}
}

func (e *Editor) keyFilters() []event.Filter {
	tag := e.Tag()
	e.filters = append(e.filters[:0],
		key.FocusFilter{Target: tag},
		key.Filter{Focus: tag, Name: key.NameReturn, Optional: anyKeyModifier},
		key.Filter{Focus: tag, Name: key.NameEnter, Optional: anyKeyModifier},
		key.Filter{Focus: tag, Name: key.NameEscape, Optional: anyKeyModifier},
		key.Filter{Focus: tag, Name: "V", Required: key.ModShortcut},
		key.Filter{Focus: tag, Name: "Z", Required: key.ModShortcut, Optional: key.ModShift},
	)
	e.filters = appendKeyFilters(e.filters, tag, e.claimed)
	if e.Mask != 0 {
		e.filters = append(e.filters,
			key.Filter{Focus: tag, Name: "C", Required: key.ModShortcut},
			key.Filter{Focus: tag, Name: "X", Required: key.ModShortcut},
		)
	}
	if e.composer.Composing() {
		e.filters = appendKeyFilters(e.filters, tag, imeOwnedKeys)
	}
	e.filters = slices.Grow(e.filters, 1)
	return e.filters
}

func appendKeyFilters(filters []event.Filter, tag event.Tag, names []key.Name) []event.Filter {
	for _, name := range names {
		filters = append(filters, key.Filter{Focus: tag, Name: name, Optional: anyKeyModifier})
	}
	return filters
}

func (e *Editor) swallow(gtx layout.Context) {
	e.filters = appendKeyFilters(e.filters[:0], e.Tag(), imeOwnedKeys)
	for {
		if _, ok := gtx.Event(e.filters...); !ok {
			return
		}
	}
}

func (e *Editor) handle(src input.Source, ev event.Event) {
	switch ev := ev.(type) {
	case editinput.Edit:
		e.settle(ev)
	case editinput.Paste:
		e.paste(ev)
	case key.SnippetEvent:
		e.snippet, e.snippetStale = key.Range(ev), true
	case key.FocusEvent:
		e.sentSnippet, e.snippetStale = key.Snippet{Range: noRuneRange}, true
		if ev.Focus {
			src.Execute(key.SoftKeyboardCmd{Show: true})
		}
	case key.Event:
		e.press(src, ev)
	}
}

func (e *Editor) paste(p editinput.Paste) {
	if p.Err != nil {
		e.emit(Event{Kind: Rejected, Err: p.Err})
		return
	}
	e.insert(p.Text)
}

func (e *Editor) press(src input.Source, k key.Event) {
	switch {
	case k.Name == key.NameReturn || k.Name == key.NameEnter:
		e.enter(k)
	case k.Name == key.NameEscape:
		e.emit(Event{Kind: Cancel, Name: k.Name, Modifiers: k.Modifiers})
	case slices.Contains(e.claimed, k.Name):
		e.emit(Event{Kind: Key, Name: k.Name, Modifiers: k.Modifiers})
	case k.Modifiers.Contain(key.ModShortcut):
		e.shortcut(src, k)
	}
}

func (e *Editor) enter(k key.Event) {
	if e.policy.Lines == textinput.MultiLine && k.Modifiers == key.ModShift {
		e.insert("\n")
		return
	}
	e.emit(Event{Kind: Submit, Name: k.Name, Modifiers: k.Modifiers})
}

func (e *Editor) shortcut(src input.Source, k key.Event) {
	switch {
	case k.Name == "V":
		e.source.RequestPaste(src, e.Tag(), e.target())
	case k.Name == "Z" && k.Modifiers.Contain(key.ModShift):
		e.redo()
	case k.Name == "Z":
		e.undo()
	}
}

func (e *Editor) emit(ev Event) {
	e.pending = append(e.pending, ev)
}

func (e *Editor) refuse(err error, candidate string) {
	e.composer.TakeRejected()
	e.rejected = candidate
	e.emit(Event{Kind: Rejected, Err: err})
}

func (e *Editor) publish() {
	d := e.composer.Draft()
	if d == e.published {
		return
	}
	e.published = d
	e.revision++
	e.emit(Event{Kind: Change})
}

func (e *Editor) settle(edit editinput.Edit) {
	before := e.Draft()
	e.composer.Cancel()
	accepted := edit.Canonical == before.Text || e.commitDiff(before, edit.Canonical)
	if accepted && e.Draft().Text == edit.Canonical {
		e.adoptEdit(edit)
	} else {
		e.showCanonical()
	}
	e.publish()
}

func (e *Editor) commitDiff(before textinput.Draft, candidate string) bool {
	r, inserted, err := editedRange(before.Text, candidate)
	if err == nil {
		err = e.composer.Select(r)
	}
	if err == nil {
		err = e.composer.Replace(inserted)
	}
	if err != nil {
		e.refuse(errors.Join(err, e.composer.Select(before.Selection)), inserted)
		return false
	}
	e.record(before, e.composer.Draft())
	return true
}

func (e *Editor) adoptEdit(edit editinput.Edit) {
	if edit.Mark.Start < 0 {
		e.adoptSelection(edit.Shown, edit.Selection)
		return
	}
	err := e.composer.Select(edit.Anchor)
	if !edit.Active {
		e.showCanonical()
		return
	}
	start, end := editinput.SpanBytes(edit.Shown, edit.Mark)
	preedit := edit.Shown[start:end]
	if err != nil {
		e.refuse(err, preedit)
		e.showCanonical()
		return
	}
	if e.composition == noRuneRange {
		e.compositions++
	}
	e.composer.Compose(preedit)
	e.composition = edit.Mark
	e.showView(edit.Shown, edit.Selection)
}

func (e *Editor) adoptSelection(text string, sel key.Range) {
	if e.composer.Select(editinput.RangeBytes(text, sel)) != nil {
		e.showCanonical()
		return
	}
	e.composition = noRuneRange
	e.showView(text, sel)
}

func (e *Editor) showCanonical() {
	d := e.composer.Draft()
	e.composition = noRuneRange
	e.showView(d.Text, key.Range{
		Start: utf8.RuneCountInString(d.Text[:d.Selection.End]),
		End:   utf8.RuneCountInString(d.Text[:d.Selection.Start]),
	})
}

func (e *Editor) showView(view string, sel key.Range) {
	if view != e.view {
		e.setWidgetText(view)
		e.view, e.snippetStale = view, true
	}
	e.widget.SetCaret(sel.Start, sel.End)
	start, end := e.widget.Selection()
	e.selection = key.Range{Start: start, End: end}
	e.boundWidgetHistory()
}

func (e *Editor) setWidgetText(next string) {
	current := e.view
	p := sharedPrefixLen(current, next)
	s := sharedSuffixLen(current[p:], next[p:])
	start := utf8.RuneCountInString(current[:p])
	e.widget.SetCaret(start, start+utf8.RuneCountInString(current[p:len(current)-s]))
	e.widget.Insert(next[p : len(next)-s])
	e.widgetEdits++
	e.widgetBytes += len(current) + len(next) - 2*(p+s)
	if shown := e.widget.Text(); shown != next {
		e.widget.SetText(next)
		e.widgetEdits++
		e.widgetBytes += len(shown) + len(next)
	}
}

func (e *Editor) boundWidgetHistory() {
	if e.widgetEdits < editorUndoSteps && e.widgetBytes < editorUndoBytes || e.composer.Composing() {
		return
	}
	caret, anchor := e.widget.Selection()
	e.widget = widget.Editor{SingleLine: e.widget.SingleLine, Mask: e.widget.Mask}
	e.widget.SetText(e.view)
	e.widget.SetCaret(caret, anchor)
	e.widgetEdits, e.widgetBytes, e.snippetStale = 0, 0, true
}

func (e *Editor) runWidget(gtx layout.Context) {
	edits := 0
	for {
		ev, ok := e.widget.Update(gtx)
		if !ok {
			break
		}
		if _, edited := ev.(widget.ChangeEvent); edited {
			edits++
		}
	}
	if edits > 0 {
		e.widgetEdits += edits
		e.adoptWidgetText()
	}
	e.adoptWidgetSelection()
	e.boundWidgetHistory()
}

func (e *Editor) adoptWidgetText() {
	shown := e.widget.Text()
	if shown == e.view {
		return
	}
	held := e.view
	p := sharedPrefixLen(held, shown)
	e.widgetBytes += len(held) + len(shown) - 2*(p+sharedSuffixLen(held[p:], shown[p:]))
	e.view, e.snippetStale = shown, true
	if e.composer.Composing() {
		e.showView(held, e.selection)
		return
	}
	if e.commitDiff(e.composer.Draft(), shown) && e.composer.Draft().Text == shown {
		e.selection = noRuneRange
	} else {
		e.showCanonical()
	}
	e.publish()
}

func (e *Editor) adoptWidgetSelection() {
	start, end := e.widget.Selection()
	sel := key.Range{Start: start, End: end}
	if sel == e.selection || e.composer.Composing() {
		return
	}
	e.selection = sel
	if e.composer.Select(editinput.RangeBytes(e.view, sel)) != nil {
		e.showCanonical()
	}
	e.publish()
}

func (e *Editor) insert(candidate string) {
	if err := e.Replace(e.composer.Draft().Selection, candidate); err != nil {
		e.emit(Event{Kind: Rejected, Err: err})
	}
}

func (e *Editor) record(before, after textinput.Draft) {
	p := sharedPrefixLen(before.Text, after.Text)
	s := sharedSuffixLen(before.Text[p:], after.Text[p:])
	for _, undone := range e.history[e.applied:] {
		e.historyBytes -= undone.size()
	}
	clear(e.history[e.applied:])
	e.history = append(e.history[:e.applied], transaction{
		at:       p,
		removed:  strings.Clone(before.Text[p : len(before.Text)-s]),
		inserted: strings.Clone(after.Text[p : len(after.Text)-s]),
		before:   before.Selection,
		after:    after.Selection,
	})
	e.historyBytes += e.history[len(e.history)-1].size()
	oldest := 0
	for kept := len(e.history); kept > editorUndoSteps || kept > 1 && e.historyBytes > editorUndoBytes; kept-- {
		e.historyBytes -= e.history[oldest].size()
		oldest++
	}
	e.history = slices.Delete(e.history, 0, oldest)
	e.applied = len(e.history)
}

func (t transaction) size() int {
	return len(t.removed) + len(t.inserted)
}

func (e *Editor) undo() {
	if e.applied == 0 {
		return
	}
	tx := e.history[e.applied-1]
	text := e.composer.Draft().Text
	if e.restore(textinput.Draft{Text: text[:tx.at] + tx.removed + text[tx.at+len(tx.inserted):], Selection: tx.before}) {
		e.applied--
	}
}

func (e *Editor) redo() {
	if e.applied == len(e.history) {
		return
	}
	tx := e.history[e.applied]
	text := e.composer.Draft().Text
	if e.restore(textinput.Draft{Text: text[:tx.at] + tx.inserted + text[tx.at+len(tx.removed):], Selection: tx.after}) {
		e.applied++
	}
}

func (e *Editor) restore(d textinput.Draft) bool {
	if err := e.adopt(d); err != nil {
		e.emit(Event{Kind: Rejected, Err: err})
		return false
	}
	return true
}

func (e *Editor) adopt(d textinput.Draft) error {
	composer, err := NewComposer(e.policy, d)
	if err != nil {
		return err
	}
	e.composer = composer
	e.showCanonical()
	e.publish()
	return nil
}

func (e *Editor) publishSelection(gtx layout.Context, visible image.Rectangle) {
	start, end := e.widget.Selection()
	gtx.Execute(key.SelectionCmd{
		Tag:               e.Tag(),
		Range:             key.Range{Start: min(start, end), End: max(start, end)},
		Caret:             e.caret(start),
		CompositionBounds: e.compositionBounds(visible),
	})
}

func (e *Editor) caret(at int) key.Caret {
	pos := e.widget.CaretCoords()
	e.regions = e.widget.Regions(at, at, e.regions)
	if len(e.regions) == 0 {
		return key.Caret{Pos: pos}
	}
	bounds := e.regions[0].Bounds
	return key.Caret{Pos: pos, Ascent: pos.Y - float32(bounds.Min.Y), Descent: float32(bounds.Max.Y) - pos.Y}
}

func (e *Editor) compositionRegions() []widget.Region {
	c := e.composition
	if c.Start < 0 || c.Start == c.End {
		return nil
	}
	e.regions = e.widget.Regions(c.Start, c.End, e.regions)
	return e.regions
}

func (e *Editor) compositionBounds(visible image.Rectangle) image.Rectangle {
	var bounds image.Rectangle
	for _, region := range e.compositionRegions() {
		bounds = bounds.Union(region.Bounds.Intersect(visible))
	}
	return bounds
}

func (e *Editor) paintComposition(gtx layout.Context, material op.CallOp, visible image.Rectangle) {
	thickness := max(gtx.Dp(unit.Dp(theme.BorderWidth)), 1)
	for _, region := range e.compositionRegions() {
		y := region.Bounds.Max.Y - max(region.Baseline/3, thickness)
		underline := image.Rect(region.Bounds.Min.X, y, region.Bounds.Max.X, y+thickness).Intersect(visible)
		if underline.Empty() {
			continue
		}
		stack := clip.Rect(underline).Push(gtx.Ops)
		material.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		stack.Pop()
	}
}

func (e *Editor) publishSnippet(gtx layout.Context) {
	if !e.snippetStale {
		return
	}
	e.snippetStale = false
	snippet := editorSnippet(e.view, e.snippet)
	if snippet == e.sentSnippet {
		return
	}
	e.sentSnippet = snippet
	gtx.Execute(key.SnippetCmd{Tag: e.Tag(), Snippet: snippet})
}

func editorSnippet(text string, r key.Range) key.Snippet {
	r = editinput.Clamp(r, utf8.RuneCountInString(text))
	start, end := editinput.SpanBytes(text, r)
	return key.Snippet{Range: r, Text: text[start:end]}
}

func sharedPrefixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && !utf8.RuneStart(a[i]) {
		i--
	}
	return i
}

func sharedSuffixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[len(a)-1-i] == b[len(b)-1-i] {
		i++
	}
	for i > 0 && !utf8.RuneStart(a[len(a)-i]) {
		i--
	}
	return i
}

func editedRange(old, next string) (textinput.Range, string, error) {
	p := sharedPrefixLen(old, next)
	s := sharedSuffixLen(old[p:], next[p:])
	r, err := textinput.PaintRange(old, textinput.Range{Start: p, End: len(old) - s})
	if err != nil {
		return r, "", err
	}
	return r, next[r.Start : len(next)-len(old)+r.End], nil
}
