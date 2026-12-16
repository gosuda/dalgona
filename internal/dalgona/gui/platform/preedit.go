//go:build gui

package platform

import (
	"unicode/utf8"

	"gioui.org/io/event"
	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
)

var noRuneRange = key.Range{Start: -1, End: -1}

func nextComposition(rest []event.Event) key.Range {
	for _, ev := range rest {
		switch ev := ev.(type) {
		case key.CompositionEvent:
			return key.Range(ev)
		case key.EditEvent, key.SelectionEvent:
			return noRuneRange
		}
	}
	return noRuneRange
}

type editKind uint8

const (
	plainEdit editKind = iota
	preeditEdit
	clearEdit
	commitEdit
)

type imeMirror struct {
	text      string
	selection key.Range
	region    key.Range
	anchor    string
	active    bool
	dirty     bool
	ended     bool
}

func (m *imeMirror) edit(ev key.EditEvent, next key.Range) {
	m.dirty = true
	r := editinput.Clamp(ev.Range, utf8.RuneCountInString(m.text))
	inserted := key.Range{Start: r.Start, End: r.Start + utf8.RuneCountInString(ev.Text)}
	kind := m.classify(r, inserted, next)
	if kind != plainEdit {
		m.enclose(r)
	}
	m.splice(r, ev.Text, inserted.End)
	switch kind {
	case commitEdit:
		m.region, m.anchor, m.active, m.ended = noRuneRange, "", false, true
	case plainEdit:
		m.ended = false
	case preeditEdit, clearEdit:
	}
}

func (m *imeMirror) classify(r, inserted, next key.Range) editKind {
	switch {
	case next.Start >= 0 && rangesTouch(next, inserted):
		return preeditEdit
	case m.region.Start < 0 || !rangesTouch(r, m.region):
		return plainEdit
	case inserted.Start == inserted.End && rangeWithin(r, m.region):
		return clearEdit
	}
	return commitEdit
}

func (m *imeMirror) mark(r key.Range) {
	m.dirty = true
	m.enclose(editinput.Clamp(r, utf8.RuneCountInString(m.text)))
	m.active = true
}

func (m *imeMirror) enclose(r key.Range) {
	if m.region.Start < 0 {
		m.region, m.anchor = r, m.slice(r)
		return
	}
	lo, hi := min(r.Start, m.region.Start), max(r.End, m.region.End)
	m.anchor = m.slice(key.Range{Start: lo, End: m.region.Start}) + m.anchor + m.slice(key.Range{Start: m.region.End, End: hi})
	m.region = key.Range{Start: lo, End: hi}
}

func (m *imeMirror) splice(r key.Range, replacement string, newEnd int) {
	start, end := editinput.SpanBytes(m.text, r)
	m.text = m.text[:start] + replacement + m.text[end:]
	m.selection = key.Range{Start: shiftRuneOffset(m.selection.Start, r, newEnd), End: shiftRuneOffset(m.selection.End, r, newEnd)}
	delta := newEnd - r.End
	switch {
	case m.region.Start < 0:
	case rangeWithin(r, m.region):
		m.region.End += delta
	case r.End <= m.region.Start:
		m.region.Start += delta
		m.region.End += delta
	}
}

func (m *imeMirror) slice(r key.Range) string {
	start, end := editinput.SpanBytes(m.text, r)
	return m.text[start:end]
}

func (m *imeMirror) canonical() (string, int) {
	if m.region.Start < 0 {
		return m.text, 0
	}
	start, end := editinput.SpanBytes(m.text, m.region)
	return m.text[:start] + m.anchor + m.text[end:], start
}

func shiftRuneOffset(pos int, r key.Range, newEnd int) int {
	switch {
	case newEnd < pos && pos <= r.End:
		return newEnd
	case r.End < pos:
		return pos + newEnd - r.End
	}
	return pos
}

func rangesTouch(a, b key.Range) bool {
	return a.Start <= b.End && b.Start <= a.End
}

func rangeWithin(inner, outer key.Range) bool {
	return outer.Start <= inner.Start && inner.End <= outer.End
}
