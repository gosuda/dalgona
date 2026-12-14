package completion

import (
	"encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

type rankVector struct {
	Name       string
	Query      string
	Limit      int
	Candidates []Candidate
	Expected   []struct {
		ID    string
		Score int
		Field int
		Spans []Span
	}
}

func (tc rankVector) check(t *testing.T) {
	t.Helper()
	got := Rank(tc.Query, tc.Candidates, tc.Limit)
	if len(got) != len(tc.Expected) {
		t.Fatalf("got %+v, want %+v", got, tc.Expected)
	}
	for i, want := range tc.Expected {
		m := got[i]
		id := tc.Candidates[m.Index].ID
		if id != want.ID || m.Score != want.Score || m.Field != want.Field || !slices.Equal(m.Spans, want.Spans) {
			t.Errorf("position %d: got %q %+v, want %+v", i, id, m, want)
		}
	}
}

func TestRankVectors(t *testing.T) {
	for _, path := range []string{"testdata/rank.json", "testdata/rank-repeated.json"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var cases []rankVector
		if err := json.Unmarshal(data, &cases, json.MatchCaseInsensitiveNames(true), json.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err)
		}
		for _, tc := range cases {
			t.Run(tc.Name, tc.check)
		}
	}
}

var queries = []string{"q", "qz", "abc", "zzzzz", "abcdefghi", "가ナ", "𐐁a\u0301λ"}

func TestExactBeatsEveryExtension(t *testing.T) {
	for _, q := range queries {
		var candidates []Candidate
		for i := range q {
			candidates = append(candidates, Candidate{Fields: []string{q[:i] + "_" + q[i:]}})
		}
		candidates = append(candidates, Candidate{Fields: []string{q + "_"}}, Candidate{Fields: []string{"", q}})
		got := Rank(q, candidates, 0)
		if len(got) != len(candidates) || got[0].Index != len(candidates)-1 || got[0].Score <= got[1].Score {
			t.Fatalf("query %q: exact not strictly first among extensions: %+v", q, got)
		}
	}
}

func TestTiesKeepInputOrderAcrossLimits(t *testing.T) {
	for _, q := range queries {
		candidates := []Candidate{{"z", []string{q + "3"}}, {"a", []string{q + "2"}}, {"m", []string{q + "1"}}}
		for limit := 1; limit <= len(candidates); limit++ {
			slices.Reverse(candidates)
			got := Rank(q, candidates, limit)
			if len(got) != limit {
				t.Fatalf("query %q: limit %d returned %+v", q, limit, got)
			}
			for i, m := range got {
				if m.Index != i {
					t.Fatalf("query %q: tie at %d reordered: %+v", q, i, got)
				}
			}
		}
	}
}

func TestSpansStayMergedInsideWinningField(t *testing.T) {
	for _, q := range queries {
		for _, gap := range []string{"", "𐐁", strings.Repeat("_", 1001)} {
			field := "𐐀" + strings.Join(strings.Split(q, ""), gap)
			candidates := []Candidate{{Fields: []string{"", field, "?"}}, {Fields: []string{q}}, {Fields: []string{q + gap}}}
			got := Rank(q, candidates, 0)
			if len(got) != len(candidates) {
				t.Fatalf("query %q lost a subsequence: %+v", q, got)
			}
			for _, m := range got {
				checkSpans(t, candidates[m.Index].Fields[m.Field], m.Spans)
			}
		}
	}
}

func checkSpans(t *testing.T, field string, spans []Span) {
	t.Helper()
	if len(spans) == 0 {
		t.Fatalf("missing highlight for %q", field)
	}
	end := -1
	size := utf8.RuneCountInString(field)
	for _, span := range spans {
		if span.Start <= end || span.Start >= span.End || span.End > size {
			t.Fatalf("invalid scalar spans %+v in %q", spans, field)
		}
		end = span.End
	}
}

func TestDisjointAlphabetsNeverMatch(t *testing.T) {
	for _, q := range queries {
		candidates := []Candidate{{}, {Fields: []string{"", "123456", strings.Repeat("!", len(q))}}}
		if got := Rank(q, candidates, 0); len(got) != 0 {
			t.Fatalf("query %q admitted disjoint text: %+v", q, got)
		}
	}
}
