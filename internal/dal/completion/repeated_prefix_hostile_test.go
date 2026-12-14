package completion

import (
	"strconv"
	"strings"
	"testing"
)

func BenchmarkRankRepeatedPrefixMiss(b *testing.B) {
	for _, size := range []int{1000, 10000, 100000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			field := strings.Repeat("a", size)
			query := field[:size/2] + "b"
			candidates := []Candidate{{Fields: []string{field}}}
			for b.Loop() {
				matches := Rank(query, candidates, 1)
				if len(matches) != 1 || matches[0].Score != 10500 {
					b.Fatalf("expected one of two distinct trigrams to match, got %+v", matches)
				}
			}
		})
	}
}
