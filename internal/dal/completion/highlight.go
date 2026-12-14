package completion

import "iter"

func (m Match) Runs(field int, text string, offset int) iter.Seq2[string, bool] {
	if m.Field != field || len(m.Spans) == 0 {
		return func(yield func(string, bool) bool) { yield(text, false) }
	}
	return func(yield func(string, bool) bool) {
		rest, pos := text, -offset
		for _, span := range m.Spans {
			before, tail := cutRunes(rest, span.Start-pos)
			if before != "" && !yield(before, false) {
				return
			}
			mark, after := cutRunes(tail, span.End-span.Start)
			if mark == "" || !yield(mark, true) {
				return
			}
			rest, pos = after, span.End
		}
		if rest != "" {
			yield(rest, false)
		}
	}
}

func cutRunes(text string, n int) (string, string) {
	for i := range text {
		if n == 0 {
			return text[:i], text[i:]
		}
		n--
	}
	return text, ""
}

func FileMatch(query, base, path string) Match {
	if query == "" {
		return Match{}
	}
	matches := Rank(query, []Candidate{{Fields: []string{base, path}}}, 1)
	if len(matches) == 0 {
		return Match{}
	}
	return matches[0]
}
