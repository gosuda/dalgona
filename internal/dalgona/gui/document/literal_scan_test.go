package document

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzLiteralBidiScan(f *testing.F) {
	for _, line := range []string{"", strings.Repeat("x", 65536), "\x00\x7f", "prefix\u061c", "한글\u202e", "\xff\u2069", "aé🙂"} {
		f.Add(line)
	}
	f.Fuzz(func(t *testing.T, line string) {
		suffix := nonASCIISuffix(line)
		start := strings.IndexFunc(line, func(r rune) bool { return r >= utf8.RuneSelf })
		if start < 0 {
			start = len(line)
		}
		if suffix != line[start:] {
			t.Fatalf("Unicode scan received %d bytes, want %d", len(suffix), len(line)-start)
		}
		want := strings.IndexFunc(line, func(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) })
		got := strings.IndexFunc(suffix, bidiControl)
		if got >= 0 {
			got += start
		}
		if got != want {
			t.Fatalf("first bidi control at byte %d, want %d", got, want)
		}
	})
}
