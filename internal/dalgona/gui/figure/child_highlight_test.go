package figure

import (
	"context"
	"encoding/binary"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
)

func TestChildHighlightPreservesCRLFByteOffsets(t *testing.T) {
	source := "package main\r\nfunc greet() string {\r\n\treturn \"héllo\"\r\n}\r\n"
	res, err := highlight(context.Background(), envelope{Language: "go"}, []byte(source))
	if err != nil {
		t.Fatalf("highlight failed: %v", err)
	}
	tokens := decodeResultTokens(t, res, len(source))
	assertChildTokenAt(t, source, tokens, "package", chroma.KeywordNamespace)
	assertChildTokenAt(t, source, tokens, "return", chroma.Keyword)
	assertChildTokenAt(t, source, tokens, "\"héllo\"", chroma.LiteralString)
}

func decodeResultTokens(t *testing.T, res *jobResult, size int) []Token {
	t.Helper()
	var data []byte
	for _, ch := range res.chunks {
		data = append(data, ch.payload...)
	}
	if len(data)%tokenRecord != 0 {
		t.Fatalf("token payload %d bytes is not a multiple of %d", len(data), tokenRecord)
	}
	out := make([]Token, 0, len(data)/tokenRecord)
	end := 0
	for i := 0; i < len(data); i += tokenRecord {
		tok := Token{
			Start: int(binary.LittleEndian.Uint32(data[i:])),
			End:   int(binary.LittleEndian.Uint32(data[i+4:])),
			Type:  binary.LittleEndian.Uint32(data[i+8:]),
		}
		if tok.Start != end || tok.End <= tok.Start || tok.End > size {
			t.Fatalf("token %d [%d,%d) breaks contiguous [0,%d) coverage", len(out), tok.Start, tok.End, size)
		}
		end = tok.End
		out = append(out, tok)
	}
	if end != size {
		t.Fatalf("tokens cover %d of %d bytes", end, size)
	}
	return out
}

func assertChildTokenAt(t *testing.T, source string, tokens []Token, substr string, want chroma.TokenType) {
	t.Helper()
	start := strings.Index(source, substr)
	if start < 0 {
		t.Fatalf("test bug: %q missing from %q", substr, source)
	}
	end := start + len(substr)
	for _, tok := range tokens {
		if tok.Start == start && tok.End == end {
			if chroma.TokenType(tok.Type) != want {
				t.Fatalf("token %q [%d,%d) has type %v, want %v", substr, start, end, chroma.TokenType(tok.Type), want)
			}
			return
		}
	}
	t.Fatalf("no token matching %q at [%d,%d)", substr, start, end)
}

type panicChildLexer struct {
	chroma.Lexer
	tokenise func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error)
}

func (l panicChildLexer) Tokenise(text string, options ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
	return l.tokenise(text, options...)
}

func TestTokeniseHighlightRecoversPanic(t *testing.T) {
	lexer := panicChildLexer{
		Lexer: lexers.Fallback,
		tokenise: func(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
			return func(yield func(chroma.Token) bool) {
				if !yield(chroma.Token{Type: chroma.Keyword, Value: "package"}) {
					return
				}
				panic(errors.New("go: state root: match timeout"))
			}, nil
		},
	}
	out, err := tokeniseHighlight(context.Background(), lexer, []byte("package main\n"))
	if err == nil {
		t.Fatal("panicking lexer must return an error")
	}
	if out != nil {
		t.Fatalf("panicking lexer returned %d partial bytes, want nil", len(out))
	}
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != FailureEngine {
		t.Fatalf("got error %v, want FailureEngine", err)
	}
}
