package completion_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/completion"
)

func TestRankRejectsTrigramsPooledAcrossFieldsAtHalfThreshold(t *testing.T) {
	candidates := []completion.Candidate{
		{Fields: []string{"abc", "bcd", "cde", "def"}},
		{Fields: []string{"abc", "abcd"}},
		{Fields: []string{"abcde"}},
	}
	for _, limit := range []int{-1, 0, 1, 2, 3} {
		got := completion.Rank("abcdef", candidates, limit)
		want := 2
		if limit == 1 {
			want = 1
		}
		if len(got) != want || got[0].Index != 2 || got[0].Field != 0 {
			t.Fatalf("limit %d: three of four must beat two, four isolated singles must miss: %+v", limit, got)
		}
		if want == 2 && (got[1].Index != 1 || got[1].Field != 1) {
			t.Fatalf("limit %d: repeated abc lost from second field at half threshold: %+v", limit, got)
		}
	}
}
