package syntax

import (
	"bytes"
	"testing"
)

func TestSymbolPreferencePreservesLowercaseContainment(t *testing.T) {
	for _, text := range []string{"", "xxSYmBol", "aaabc", "aKB", "ſ", "Σς", "İ", "éABC", "x\xff", "@_[]"} {
		data := []byte(text)
		for _, query := range []string{"", "symbol", "aabc", "akb", "s", "σ", "ς", "i", "abc", "�", "@_[]", "`"} {
			needle := []byte(query)
			if containsSymbol(data, needle) != bytes.Contains(bytes.ToLower(data), needle) {
				t.Fatalf("preference changed for %q in %q", query, text)
			}
		}
	}
}

func TestAbsentSymbolDoesNotCopyASCIIFile(t *testing.T) {
	data := bytes.Repeat([]byte("Example\n"), 8192)
	needle := []byte("absent")
	allocations := testing.AllocsPerRun(3, func() {
		if containsSymbol(data, needle) {
			t.Fatal("matched absent symbol")
		}
	})
	if allocations != 0 {
		t.Fatalf("ASCII miss allocated %.0f objects per file", allocations)
	}
}

func BenchmarkAbsentSymbolFile(b *testing.B) {
	data := bytes.Repeat([]byte("Example\n"), 8192)
	needle := []byte("absent")
	for b.Loop() {
		if containsSymbol(data, needle) {
			b.Fatal("matched absent symbol")
		}
	}
}
