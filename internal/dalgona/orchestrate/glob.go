package orchestrate

import (
	"path"
	"strings"
	"unicode/utf8"
)

type globAtomKind uint8

const (
	atomLit globAtomKind = iota
	atomAny
	atomStar
	atomClass
)

type globAtom struct {
	kind globAtomKind
	lit  rune
	expr string
}

func hasGlobMeta(s string) bool {
	return strings.ContainsAny(s, "*?[")
}

func validGlobPart(part string) bool {
	if part == "**" || !hasGlobMeta(part) {
		return true
	}
	_, err := path.Match(part, "")
	return err == nil
}

func ClaimedByWrites(writes []string, relPath string) bool {
	for _, claim := range writes {
		if ClaimMatches(claim, relPath) {
			return true
		}
	}
	return false
}

func ClaimMatches(claim, relPath string) bool {
	clean := strings.TrimPrefix(relPath, "./")
	if clean == "" {
		return false
	}
	if claim == "." {
		return true
	}
	if !hasGlobMeta(claim) {
		return clean == claim || strings.HasPrefix(clean, claim+"/")
	}
	return matchSegments(strings.Split(claim, "/"), strings.Split(clean, "/"))
}

func claimSegments(claim string) []string {
	if claim == "." {
		return []string{"**"}
	}
	segs := strings.Split(claim, "/")
	if !hasGlobMeta(claim) {
		return append(segs, "**")
	}
	return segs
}

func matchSegments(pat, segs []string) bool {
	prev := make([]bool, len(segs)+1)
	prev[0] = true
	for _, p := range pat {
		curr := make([]bool, len(segs)+1)
		stepMatchRow(p, segs, prev, curr)
		prev = curr
	}
	return prev[len(segs)]
}

func stepMatchRow(p string, segs []string, prev, curr []bool) {
	if p == "**" {
		curr[0] = prev[0]
		for j := 1; j <= len(segs); j++ {
			curr[j] = prev[j] || curr[j-1]
		}
		return
	}
	for j := 1; j <= len(segs); j++ {
		if prev[j-1] && segMatches(p, segs[j-1]) {
			curr[j] = true
		}
	}
}

func segMatches(pat, seg string) bool {
	if !hasGlobMeta(pat) {
		return pat == seg
	}
	ok, err := path.Match(pat, seg)
	return err == nil && ok
}

func segmentsOverlap(a, b []string) bool {
	n, m := len(a), len(b)
	dp := make([][]bool, n+1)
	for i := range dp {
		dp[i] = make([]bool, m+1)
	}
	dp[n][m] = true
	for i := n; i >= 0; i-- {
		for j := m; j >= 0; j-- {
			if i < n || j < m {
				dp[i][j] = overlapSegCell(a, b, dp, i, j)
			}
		}
	}
	return dp[0][0]
}

func isDoubleStar(s []string, i int) bool {
	return i < len(s) && s[i] == "**"
}

func isStarAtom(s []globAtom, i int) bool {
	return i < len(s) && s[i].kind == atomStar
}

func matchStarCellA(dp [][]bool, i, j, limitB int) bool {
	if dp[i+1][j] {
		return true
	}
	return j < limitB && dp[i][j+1]
}

func matchStarCellB(dp [][]bool, i, j, limitA int) bool {
	if dp[i][j+1] {
		return true
	}
	return i < limitA && dp[i+1][j]
}

func overlapSegCell(a, b []string, dp [][]bool, i, j int) bool {
	if isDoubleStar(a, i) {
		return matchStarCellA(dp, i, j, len(b))
	}
	if isDoubleStar(b, j) {
		return matchStarCellB(dp, i, j, len(a))
	}
	if i == len(a) || j == len(b) {
		return false
	}
	return dp[i+1][j+1] && singleSegmentOverlap(a[i], b[j])
}

func singleSegmentOverlap(p1, p2 string) bool {
	g1, g2 := hasGlobMeta(p1), hasGlobMeta(p2)
	if !g1 && !g2 {
		return p1 == p2
	}
	if !g1 {
		return segMatches(p2, p1)
	}
	if !g2 {
		return segMatches(p1, p2)
	}
	return atomsOverlap(parseGlobAtoms(p1), parseGlobAtoms(p2))
}

func parseGlobAtoms(pat string) []globAtom {
	var out []globAtom
	for i := 0; i < len(pat); {
		atom, next := nextGlobAtom(pat, i)
		out = append(out, atom)
		i = next
	}
	return out
}

func nextGlobAtom(pat string, i int) (globAtom, int) {
	switch pat[i] {
	case '*':
		return globAtom{kind: atomStar}, i + 1
	case '?':
		return globAtom{kind: atomAny}, i + 1
	case '[':
		end := scanGlobClass(pat, i)
		return globAtom{kind: atomClass, expr: pat[i : end+1]}, end + 1
	default:
		r, size := utf8.DecodeRuneInString(pat[i:])
		return globAtom{kind: atomLit, lit: r}, i + size
	}
}

func scanGlobClass(pat string, start int) int {
	j := start + 1
	if j < len(pat) && pat[j] == '^' {
		j++
	}
	if j < len(pat) && pat[j] == ']' {
		j++
	}
	for j < len(pat) && pat[j] != ']' {
		j++
	}
	if j >= len(pat) {
		return len(pat) - 1
	}
	return j
}

func atomsOverlap(a, b []globAtom) bool {
	n, m := len(a), len(b)
	dp := make([][]bool, n+1)
	for i := range dp {
		dp[i] = make([]bool, m+1)
	}
	dp[n][m] = true
	for i := n; i >= 0; i-- {
		for j := m; j >= 0; j-- {
			if i < n || j < m {
				dp[i][j] = overlapAtomCell(a, b, dp, i, j)
			}
		}
	}
	return dp[0][0]
}

func overlapAtomCell(a, b []globAtom, dp [][]bool, i, j int) bool {
	if isStarAtom(a, i) {
		return matchStarCellA(dp, i, j, len(b))
	}
	if isStarAtom(b, j) {
		return matchStarCellB(dp, i, j, len(a))
	}
	if i == len(a) || j == len(b) {
		return false
	}
	return dp[i+1][j+1] && singleAtomOverlap(a[i], b[j])
}

func singleAtomOverlap(a, b globAtom) bool {
	if a.kind == atomAny || b.kind == atomAny {
		return true
	}
	if a.kind == atomLit && b.kind == atomLit {
		return a.lit == b.lit
	}
	if a.kind == atomLit && b.kind == atomClass {
		return segMatches(b.expr, string(a.lit))
	}
	if b.kind == atomLit && a.kind == atomClass {
		return segMatches(a.expr, string(b.lit))
	}
	return classesOverlap(a.expr, b.expr)
}

func classesOverlap(e1, e2 string) bool {
	if strings.HasPrefix(e1, "[^") || strings.HasPrefix(e2, "[^") || hasNonASCII(e1) || hasNonASCII(e2) {
		return true
	}
	for ch := byte(32); ch < 127; ch++ {
		if ch == '/' {
			continue
		}
		s := string(ch)
		if segMatches(e1, s) && segMatches(e2, s) {
			return true
		}
	}
	return false
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}
