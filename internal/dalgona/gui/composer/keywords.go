//go:build gui

package composer

import (
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/keyword"
)

const keywordMatchLimit = 64 << 10

type KeywordSpan struct {
	Word  string
	Bytes textinput.Range
	Runes textinput.Range
	Paint textinput.Range
}

func KeywordSpans(text string, matches []rpc.KeywordMatch) ([]KeywordSpan, bool) {
	valid, ok := keyword.Spans(text, matches)
	if !ok {
		return nil, false
	}
	spans := make([]KeywordSpan, len(valid))
	runes := runeCounter{text: text}
	for i, s := range valid {
		paintStart := runes.at(s.Paint.Start)
		start, end := runes.at(s.Bytes.Start), runes.at(s.Bytes.End)
		spans[i] = KeywordSpan{
			Word:  s.Word,
			Bytes: s.Bytes,
			Runes: textinput.Range{Start: start, End: end},
			Paint: textinput.Range{Start: paintStart, End: runes.at(s.Paint.End)},
		}
	}
	return spans, true
}

type runeCounter struct {
	text  string
	bytes int
	runes int
}

func (c *runeCounter) at(offset int) int {
	if offset < c.bytes {
		c.bytes, c.runes = 0, 0
	}
	c.runes += utf8.RuneCountInString(c.text[c.bytes:offset])
	c.bytes = offset
	return c.runes
}

func KeywordWords(spans []KeywordSpan) string {
	words := make([]string, len(spans))
	for i, s := range spans {
		words[i] = s.Word
	}
	return keyword.Label(words)
}
