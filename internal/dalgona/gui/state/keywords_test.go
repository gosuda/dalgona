package state

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func TestSpansValidatesRangesAndExpandsGraphemePaint(t *testing.T) {
	text := "한국어 test e\u0301x"
	spans, ok := Spans(text, []rpc.KeywordMatch{
		{Word: "test", ByteRange: rpc.ByteRange{Start: 10, End: 14}},
		{Word: "e", ByteRange: rpc.ByteRange{Start: 15, End: 16}},
	})
	if !ok || len(spans) != 2 {
		t.Fatalf("Spans = %+v, %v", spans, ok)
	}
	if spans[0].Bytes != (textinput.Range{Start: 10, End: 14}) || spans[0].Paint != spans[0].Bytes {
		t.Fatalf("first span = %+v", spans[0])
	}
	if spans[1].Bytes != (textinput.Range{Start: 15, End: 16}) || spans[1].Paint != (textinput.Range{Start: 15, End: 18}) {
		t.Fatalf("grapheme span = %+v", spans[1])
	}
}

func TestSpansRejectsInvalidUTF8AndMalformedRanges(t *testing.T) {
	if spans, ok := Spans("\xffbad", nil); ok || spans != nil {
		t.Fatalf("invalid utf8 accepted: %+v %v", spans, ok)
	}
	text := "한국어 test"
	cases := [][]rpc.KeywordMatch{
		{{Word: "x", ByteRange: rpc.ByteRange{Start: 1, End: 3}}},
		{{Word: "x", ByteRange: rpc.ByteRange{Start: 10, End: 15}}},
		{{Word: "x", ByteRange: rpc.ByteRange{Start: 4, End: 4}}},
		{{Word: "x", ByteRange: rpc.ByteRange{Start: -1, End: 3}}},
		{{Word: "a", ByteRange: rpc.ByteRange{Start: 10, End: 14}}, {Word: "b", ByteRange: rpc.ByteRange{Start: 0, End: 3}}},
		{{Word: "a", ByteRange: rpc.ByteRange{Start: 10, End: 14}}, {Word: "b", ByteRange: rpc.ByteRange{Start: 12, End: 14}}},
	}
	for _, matches := range cases {
		if spans, ok := Spans(text, matches); ok || spans != nil {
			t.Errorf("Spans(%+v) = %+v, %v; want rejected", matches, spans, ok)
		}
	}
}

func TestLabelDeduplicatesWordsInOrder(t *testing.T) {
	if got := Label(nil); got != "" {
		t.Fatalf("Label(nil) = %q, want empty", got)
	}
	if got := Label([]string{"plan", "think", "plan", "verify"}); got != "Keywords: plan, think, verify" {
		t.Fatalf("Label = %q", got)
	}
}
