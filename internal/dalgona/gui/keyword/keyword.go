package keyword

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type Span struct {
	Word  string
	Bytes textinput.Range
	Paint textinput.Range
}

func Spans(text string, matches []rpc.KeywordMatch) ([]Span, bool) {
	if !utf8.ValidString(text) {
		return nil, false
	}
	spans := make([]Span, 0, len(matches))
	previous := 0
	for _, m := range matches {
		r := textinput.Range{Start: m.ByteRange.Start, End: m.ByteRange.End}
		if r.Start < previous || r.End <= r.Start {
			return nil, false
		}
		paint, err := textinput.PaintRange(text, r)
		if err != nil {
			return nil, false
		}
		spans = append(spans, Span{Word: m.Word, Bytes: r, Paint: paint})
		previous = r.End
	}
	return spans, true
}

func Label(words []string) string {
	var unique []string
	for _, w := range words {
		if !slices.Contains(unique, w) {
			unique = append(unique, w)
		}
	}
	if len(unique) == 0 {
		return ""
	}
	return "Keywords: " + strings.Join(unique, ", ")
}
