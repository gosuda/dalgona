//go:build gui

package platform

import (
	"runtime"

	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
)

type EditorInput struct {
	Clipboard     func() ClipboardReader
	Wake          func()
	UnmarkCommits bool

	paste pasteTransaction
	batch []event.Event
}

func NewEditorInput() *EditorInput {
	return &EditorInput{UnmarkCommits: runtime.GOOS == "darwin"}
}

type editorDrain struct {
	input  *EditorInput
	yield  func(event.Event) editinput.State
	target editinput.Target
	ime    imeMirror
}

func (e *EditorInput) Drain(src input.Source, tag event.Tag, filters []event.Filter, initial editinput.State, yield func(event.Event) editinput.State) {
	filters = append(filters, PasteFilter(tag))
	for {
		ev, ok := src.Event(filters...)
		if !ok {
			break
		}
		e.batch = append(e.batch, ev)
	}
	if len(e.batch) == 0 {
		return
	}
	d := editorDrain{input: e, yield: yield}
	d.rebase(initial)
	for i, ev := range e.batch {
		d.handle(ev, e.batch[i+1:])
	}
	d.settle()
	clear(e.batch)
	e.batch = e.batch[:0]
}

func (d *editorDrain) rebase(state editinput.State) {
	d.target = state.Target
	d.ime = imeMirror{
		text:      state.Shown,
		selection: state.Selection,
		region:    state.Mark,
		active:    state.Composing,
		ended:     d.ime.ended,
	}
	if state.Composing {
		draft := state.Draft
		d.ime.anchor = draft.Text[draft.Selection.Start:draft.Selection.End]
	}
}

func (d *editorDrain) handle(ev event.Event, rest []event.Event) {
	switch ev := ev.(type) {
	case key.EditEvent:
		d.ime.edit(ev, nextComposition(rest))
	case key.CompositionEvent:
		d.mark(key.Range(ev))
	case key.SelectionEvent:
		d.ime.selection, d.ime.dirty = key.Range(ev), true
	case key.SnippetEvent, key.FocusEvent:
		d.notify(ev)
	case key.Event:
		d.press(ev)
	case transfer.DataEvent:
		d.transfer(ev)
	}
}

func (d *editorDrain) notify(ev event.Event) {
	state := d.yield(ev)
	if !d.ime.dirty {
		d.rebase(state)
	}
	if focus, ok := ev.(key.FocusEvent); ok && !focus.Focus && d.ime.region.Start >= 0 {
		d.ime.active, d.ime.dirty = false, true
		d.settle()
	}
}

func (d *editorDrain) mark(r key.Range) {
	m := &d.ime
	if r.Start >= 0 {
		m.mark(r)
		return
	}
	m.dirty = true
	m.ended = m.ended || m.active
	m.active = false
	if m.region.Start < 0 || m.region.Start == m.region.End {
		return
	}
	if d.input.UnmarkCommits {
		m.region, m.anchor = noRuneRange, ""
		return
	}
	d.settle()
}

func (d *editorDrain) press(k key.Event) {
	if k.State != key.Press || d.ime.active {
		return
	}
	if d.ime.ended {
		d.ime.ended = false
		return
	}
	d.settle()
	d.rebase(d.yield(k))
}

func (d *editorDrain) transfer(ev transfer.DataEvent) {
	if !d.input.paste.waiting {
		return
	}
	d.settle()
	d.rebase(d.yield(d.input.transferred(ev, d.target)))
}

func (d *editorDrain) settle() {
	m := &d.ime
	if !m.dirty {
		return
	}
	candidate, at := m.canonical()
	d.rebase(d.yield(editinput.Edit{
		Canonical: candidate,
		Shown:     m.text,
		Selection: m.selection,
		Mark:      m.region,
		Anchor:    textinput.Range{Start: at, End: at + len(m.anchor)},
		Active:    m.active,
	}))
}
