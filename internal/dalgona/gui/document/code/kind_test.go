package code

import (
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
)

func TestKindOfMapsChromaTypesToRegisteredKinds(t *testing.T) {
	cases := map[chroma.TokenType]Kind{
		chroma.Keyword:         Keyword,
		chroma.KeywordType:     Keyword,
		chroma.NameFunction:    Name,
		chroma.NameVariable:    Name,
		chroma.LiteralString:   String,
		chroma.LiteralNumber:   Number,
		chroma.Operator:        Operator,
		chroma.Punctuation:     Punctuation,
		chroma.CommentSingle:   Comment,
		chroma.GenericStrong:   Generic,
		chroma.GenericInserted: Added,
		chroma.GenericDeleted:  Removed,
		chroma.Error:           Error,
		chroma.Text:            PlainText,
	}
	for token, want := range cases {
		if got := KindOf(token); got != want {
			t.Errorf("KindOf(%v) = %v, want %v", token, got, want)
		}
	}
}

func TestHighlightPreservesCRLFByteOffsets(t *testing.T) {
	type probe struct {
		lexeme string
		kind   Kind
	}
	cases := []struct {
		name   string
		lang   string
		source string
		probes []probe
	}{
		{
			name:   "go crlf",
			lang:   "go",
			source: "package main\r\nfunc greet() string {\r\n\treturn \"héllo\"\r\n}\r\n",
			probes: []probe{
				{lexeme: "package", kind: Keyword},
				{lexeme: "func", kind: Keyword},
				{lexeme: "greet", kind: Name},
				{lexeme: "return", kind: Keyword},
				{lexeme: "\"héllo\"", kind: String},
			},
		},
		{
			name:   "python crlf",
			lang:   "python",
			source: "def add(x):\r\n    return x + 1\r\n",
			probes: []probe{
				{lexeme: "def", kind: Keyword},
				{lexeme: "add", kind: Name},
				{lexeme: "return", kind: Keyword},
				{lexeme: "1", kind: Number},
			},
		},
		{
			name:   "go bare cr",
			lang:   "go",
			source: "package main\rvar n = 42\r",
			probes: []probe{
				{lexeme: "package", kind: Keyword},
				{lexeme: "var", kind: Keyword},
				{lexeme: "42", kind: Number},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := Highlight(tc.source, tc.lang)
			if err != nil {
				t.Fatalf("Highlight(%s): %v", tc.lang, err)
			}
			tileCheck(t, tc.source, b.Spans)
			for _, p := range tc.probes {
				assertSpanAt(t, tc.source, b.Spans, p.lexeme, p.kind)
			}
		})
	}
}

func assertSpanAt(t *testing.T, source string, spans []Span, lexeme string, kind Kind) {
	t.Helper()
	start := strings.Index(source, lexeme)
	if start < 0 {
		t.Fatalf("test bug: %q missing from %q", lexeme, source)
	}
	end := start + len(lexeme)
	for _, s := range spans {
		if s.Start == start && s.End == end {
			if s.Kind != kind {
				t.Fatalf("span for %q [%d,%d) has kind %v, want %v", lexeme, start, end, s.Kind, kind)
			}
			return
		}
	}
	t.Fatalf("no span matching %q at [%d,%d) in %+v", lexeme, start, end, spans)
}

type panicLexer struct {
	chroma.Lexer
	tokenise func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error)
}

func (l panicLexer) Tokenise(text string, options ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
	return l.tokenise(text, options...)
}

func TestLexSpansRecoversPanic(t *testing.T) {
	src := "package main\n"
	cases := []struct {
		name     string
		tokenise func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error)
	}{
		{
			name: "iterator timeout panic",
			tokenise: func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
				return func(yield func(chroma.Token) bool) {
					if !yield(chroma.Token{Type: chroma.Keyword, Value: "package"}) {
						return
					}
					panic(errors.New("go: state root: match timeout"))
				}, nil
			},
		},
		{
			name: "tokenise panic",
			tokenise: func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
				panic("lexer panic")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spans, ok := lexSpans(panicLexer{Lexer: lexers.Fallback, tokenise: tc.tokenise}, src)
			if ok {
				t.Fatal("panicking lexer reported success")
			}
			if len(spans) != 1 || spans[0] != (Span{Start: 0, End: len(src), Kind: PlainText}) {
				t.Fatalf("got spans %+v, want plain fallback", spans)
			}
		})
	}
}
