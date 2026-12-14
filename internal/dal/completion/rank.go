package completion

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"golang.org/x/text/unicode/norm"
)

type Candidate struct {
	ID     string
	Fields []string
}

type Span struct {
	Start, End int
}

type Match struct {
	Index, Score, Field int
	Spans               []Span
}

type ranker struct {
	query      []rune
	prefix     []int
	seen       map[[3]rune]int
	generation int
	field      []rune
	spans      []Span
	best       []Span
	alternate  *ranker
	decomposed string
	decomposes bool
}

func newRanker(query string) *ranker {
	r := ranker{query: fold(nil, query), seen: make(map[[3]rune]int), decomposed: norm.NFD.String(query)}
	r.prefix = make([]int, len(r.query))
	for i := 1; i < len(r.query); i++ {
		r.prefix[i] = r.advance(r.prefix[i-1], r.query[i])
	}
	for i := 2; i < len(r.query); i++ {
		r.seen[[3]rune(r.query[i-2:i+1])] = 0
	}
	r.decomposes = r.decomposed != query
	return &r
}

func Rank(query string, candidates []Candidate, limit int) []Match {
	if limit <= 0 || limit > len(candidates) {
		limit = len(candidates)
	}
	if query == "" {
		matches := make([]Match, limit)
		for i := range matches {
			matches[i].Index = i
		}
		return matches
	}
	r := newRanker(norm.NFC.String(query))
	var matches []Match
	for i, candidate := range candidates {
		if match := r.match(i, candidate.Fields); match.Score > 0 {
			matches = append(matches, match)
		}
	}
	slices.SortFunc(matches, func(a, b Match) int {
		return cmp.Or(b.Score-a.Score, a.Field-b.Field, a.Index-b.Index)
	})
	return matches[:min(limit, len(matches))]
}

func fold(dst []rune, text string) []rune {
	for _, c := range text {
		dst = append(dst, unicode.ToLower(c))
	}
	return dst
}

func (r *ranker) scoreField(text string) (int, norm.Form) {
	composed := norm.NFC.String(text)
	r.field = fold(r.field[:0], composed)
	r.spans = r.spans[:0]
	score := r.score()
	if score > 0 {
		return score, norm.NFC
	}
	decomposed := norm.NFD.String(composed)
	if decomposed == composed && !r.decomposes {
		return score, norm.NFC
	}
	if r.alternate == nil {
		r.alternate = newRanker(r.decomposed)
	}
	a := r.alternate
	a.field = fold(a.field[:0], decomposed)
	a.spans = a.spans[:0]
	score = a.score()
	r.spans, a.spans = a.spans, r.spans
	return score, norm.NFD
}

func (r *ranker) match(index int, fields []string) Match {
	best := Match{Index: index}
	var winningForm norm.Form
	for i, text := range fields {
		score, form := r.scoreField(text)
		if score > best.Score {
			best.Score, best.Field = score, i
			winningForm = form
			r.best, r.spans = r.spans, r.best
		}
		if score >= 50000 {
			break
		}
	}
	if best.Score > 0 {
		best.Spans = originalSpans(fields[best.Field], winningForm, r.best)
	}
	return best
}

func (r *ranker) advance(n int, c rune) int {
	for n > 0 && r.query[n] != c {
		n = r.prefix[n-1]
	}
	if r.query[n] == c {
		n++
	}
	return n
}

func (r *ranker) score() int {
	n := 0
	for i, c := range r.field {
		n = r.advance(n, c)
		if n == len(r.query) {
			start := i + 1 - n
			r.spans = append(r.spans, Span{start, i + 1})
			return r.contiguous(start)
		}
	}
	gaps := r.subsequence()
	shared := r.overlap()
	bonus := 1000 * shared / max(1, len(r.seen))
	if gaps >= 0 {
		return 20000 + bonus - min(999, gaps)
	}
	if shared > 0 && 2*shared >= len(r.seen) {
		return 10000 + bonus
	}
	return 0
}

func (r *ranker) contiguous(start int) int {
	bonus := 0
	if len(r.query) >= 3 {
		bonus = 1000
	}
	switch {
	case len(r.query) == len(r.field):
		return 50000 + bonus
	case start == 0:
		return 40000 + bonus
	default:
		return 30000 + bonus
	}
}

func (r *ranker) subsequence() int {
	n := 0
	for i, c := range r.field {
		if c != r.query[n] {
			continue
		}
		r.highlight(i, i+1)
		n++
		if n == len(r.query) {
			return i + 1 - r.spans[0].Start - n
		}
	}
	r.spans = r.spans[:0]
	return -1
}

func (r *ranker) overlap() int {
	if len(r.seen) == 0 {
		return 0
	}
	r.generation++
	highlight := len(r.spans) == 0
	shared := 0
	for i := 2; i < len(r.field); i++ {
		key := [3]rune(r.field[i-2 : i+1])
		last, ok := r.seen[key]
		if !ok {
			continue
		}
		if last != r.generation {
			r.seen[key] = r.generation
			shared++
		}
		if highlight {
			r.highlight(i-2, i+1)
		}
	}
	return shared
}

func originalSpans(text string, form norm.Form, spans []Span) []Span {
	if len(text) == utf8.RuneCountInString(text) && !strings.Contains(text, "\r\n") {
		return slices.Clone(spans)
	}
	var marked ranker
	scalar, key := 0, 0
	for len(spans) > 0 && text != "" {
		end, _ := textinput.NextClusterBoundary(text, 0)
		cluster := text[:end]
		text = text[end:]
		next := scalar + utf8.RuneCountInString(cluster)
		key += utf8.RuneCountInString(form.String(cluster))
		if spans[0].Start < key {
			marked.highlight(scalar, next)
		}
		for len(spans) > 0 && spans[0].End <= key {
			spans = spans[1:]
		}
		scalar = next
	}
	return marked.spans
}

func (r *ranker) highlight(start, end int) {
	last := len(r.spans) - 1
	if last >= 0 && r.spans[last].End >= start {
		r.spans[last].End = end
		return
	}
	r.spans = append(r.spans, Span{start, end})
}
