//go:build gui

package shell

import (
	"slices"
	"strings"
	"unicode"

	"github.com/gosuda/dalgona/internal/dal/completion"
)

const (
	hangulBase = 0xAC00
	hangulLast = 0xD7A3
	jungCount  = 21
	jongCount  = 28
)

var (
	choRunes  = []rune("ㄱㄲㄴㄷㄸㄹㅁㅂㅃㅅㅆㅇㅈㅉㅊㅋㅌㅍㅎ")
	jungRunes = []rune("ㅏㅐㅑㅒㅓㅔㅕㅖㅗㅘㅙㅚㅛㅜㅝㅞㅟㅠㅡㅢㅣ")
	jongRunes = []rune(" ㄱㄲㄳㄴㄵㄶㄷㄹㄺㄻㄼㄽㄾㄿㅀㅁㅂㅄㅅㅆㅇㅈㅊㅋㅌㅍㅎ")
	compounds = map[rune][]rune{
		'ㅘ': []rune("ㅗㅏ"), 'ㅙ': []rune("ㅗㅐ"), 'ㅚ': []rune("ㅗㅣ"), 'ㅝ': []rune("ㅜㅓ"),
		'ㅞ': []rune("ㅜㅔ"), 'ㅟ': []rune("ㅜㅣ"), 'ㅢ': []rune("ㅡㅣ"),
		'ㄳ': []rune("ㄱㅅ"), 'ㄵ': []rune("ㄴㅈ"), 'ㄶ': []rune("ㄴㅎ"), 'ㄺ': []rune("ㄹㄱ"),
		'ㄻ': []rune("ㄹㅁ"), 'ㄼ': []rune("ㄹㅂ"), 'ㄽ': []rune("ㄹㅅ"), 'ㄾ': []rune("ㄹㅌ"),
		'ㄿ': []rune("ㄹㅍ"), 'ㅀ': []rune("ㄹㅎ"), 'ㅄ': []rune("ㅂㅅ"),
	}
	qwertyMap = map[rune]rune{
		'ㅂ': 'q', 'ㅈ': 'w', 'ㄷ': 'e', 'ㄱ': 'r', 'ㅅ': 't', 'ㅛ': 'y', 'ㅕ': 'u', 'ㅑ': 'i', 'ㅐ': 'o', 'ㅔ': 'p',
		'ㅁ': 'a', 'ㄴ': 's', 'ㅇ': 'd', 'ㄹ': 'f', 'ㅎ': 'g', 'ㅗ': 'h', 'ㅓ': 'j', 'ㅏ': 'k', 'ㅣ': 'l',
		'ㅋ': 'z', 'ㅌ': 'x', 'ㅊ': 'c', 'ㅍ': 'v', 'ㅠ': 'b', 'ㅜ': 'n', 'ㅡ': 'm',
		'ㅃ': 'q', 'ㅉ': 'w', 'ㄸ': 'e', 'ㄲ': 'r', 'ㅆ': 't', 'ㅒ': 'o', 'ㅖ': 'p',
	}
)

func hangulKeys(dst []rune, r rune) []rune {
	add := func(j rune) {
		if c, ok := compounds[j]; ok {
			dst = append(dst, c...)
		} else if j != ' ' {
			dst = append(dst, j)
		}
	}
	switch {
	case r >= hangulBase && r <= hangulLast:
		i := int(r - hangulBase)
		add(choRunes[i/(jungCount*jongCount)])
		add(jungRunes[i/jongCount%jungCount])
		add(jongRunes[i%jongCount])
	case r >= 'ㄱ' && r <= 'ㅣ':
		add(r)
	}
	return dst
}

func hangulInitial(r rune) rune {
	if r < hangulBase || r > hangulLast {
		return 0
	}
	return choRunes[int(r-hangulBase)/(jungCount*jongCount)]
}

func hangulMatchAt(s []rune, i int, q rune, last []rune) int {
	if last == nil {
		if q >= 'ㄱ' && q <= 'ㅎ' && hangulInitial(s[i]) == q {
			return 1
		}
		return 0
	}
	return hangulPrefixMatch(s, i, last)
}

func hangulPrefixMatch(s []rune, i int, last []rune) int {
	if len(last) == 0 {
		return 0
	}
	var buf [10]rune
	have := hangulKeys(buf[:0], s[i])
	firstLen := len(have)
	if firstLen == 0 {
		return 0
	}
	if i+1 < len(s) {
		have = hangulKeys(have, s[i+1])
	}
	if len(last) > len(have) || !slices.Equal(last, have[:len(last)]) {
		return 0
	}
	if len(last) > firstLen {
		return 2
	}
	return 1
}

func hangulQwerty(s string) (string, bool) {
	var out, ks []rune
	hasHangul := false
	for _, r := range s {
		ks = hangulKeys(ks[:0], r)
		if len(ks) == 0 {
			out = append(out, r)
			continue
		}
		hasHangul = true
		for _, k := range ks {
			if l, ok := qwertyMap[k]; ok {
				out = append(out, l)
			}
		}
	}
	return string(out), hasHangul
}

func mappedHangulQuery(field string, want, lastKeys []rune) string {
	runes := []rune(field)
	var mapped []rune
	j := 0
	for i := 0; i < len(runes); i++ {
		take := matchRuneAt(runes, i, want, j, lastKeys)
		if take == 0 {
			continue
		}
		mapped = append(mapped, runes[i:i+take]...)
		j++
		if j == len(want) {
			return string(mapped)
		}
		i += take - 1
	}
	return ""
}

func matchRuneAt(runes []rune, i int, want []rune, j int, lastKeys []rune) int {
	if unicode.ToLower(runes[i]) == want[j] {
		return 1
	}
	var last []rune
	if j == len(want)-1 {
		last = lastKeys
	}
	return hangulMatchAt(runes, i, want[j], last)
}

func rankHangulField(fields []string, want, lastKeys []rune) completion.Match {
	var best completion.Match
	for i, field := range fields {
		query := mappedHangulQuery(field, want, lastKeys)
		if query == "" {
			continue
		}
		match := completion.Rank(query, []completion.Candidate{{Fields: fields[i : i+1]}}, 1)[0]
		if match.Score > best.Score {
			best = match
			best.Field = i
		}
	}
	return best
}

func paletteMatches(query string, candidates []completion.Candidate) []completion.Match {
	matches := completion.Rank(query, candidates, 0)
	if len(matches) == len(candidates) || !strings.ContainsFunc(query, func(r rune) bool { return unicode.Is(unicode.Hangul, r) }) {
		return matches
	}
	qwerty, ok := hangulQwerty(query)
	if !ok {
		return matches
	}
	for _, match := range matches {
		candidates[match.Index].Fields = nil
	}
	want := []rune(strings.ToLower(query))
	lastKeys := hangulKeys(nil, want[len(want)-1])
	for i, candidate := range candidates {
		match := rankHangulField(candidate.Fields, want, lastKeys)
		if match.Score > 0 {
			match.Index = i
			matches = append(matches, match)
			candidates[i].Fields = nil
		}
	}
	return append(matches, completion.Rank(qwerty, candidates, 0)...)
}
