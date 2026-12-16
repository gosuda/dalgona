//go:build gui

package editinput

import (
	"unicode/utf8"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type Target struct {
	Revision    uint64
	Composition uint64
	Composing   bool
}

type State struct {
	Target
	Draft     textinput.Draft
	Shown     string
	Selection key.Range
	Mark      key.Range
}

type Edit struct {
	Canonical string
	Shown     string
	Selection key.Range
	Mark      key.Range
	Anchor    textinput.Range
	Active    bool
}

func (Edit) ImplementsEvent() {}

type Paste struct {
	Text string
	Err  error
}

func (Paste) ImplementsEvent() {}

func Clamp(r key.Range, length int) key.Range {
	if r.Start > r.End {
		r.Start, r.End = r.End, r.Start
	}
	return key.Range{Start: min(max(r.Start, 0), length), End: min(max(r.End, 0), length)}
}

func SpanBytes(s string, r key.Range) (start, end int) {
	start = byteOffset(s, r.Start)
	return start, start + byteOffset(s[start:], r.End-r.Start)
}

func RangeBytes(s string, r key.Range) textinput.Range {
	start, end := SpanBytes(s, Clamp(r, utf8.RuneCountInString(s)))
	return textinput.Range{Start: start, End: end}
}

func byteOffset(s string, runes int) int {
	for i := range s {
		if runes <= 0 {
			return i
		}
		runes--
	}
	return len(s)
}
