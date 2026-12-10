//go:build gui

package composer

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type mention struct {
	span  textinput.Range
	query string
}

type mentionSpec struct {
	raw         string
	fileQuery   string
	lineSuffix  string
	folderOnly  bool
	wantSymbols bool
}

func mentionAt(text string, caret int) (mention, bool) {
	if caret < 0 || caret > len(text) || !utf8.ValidString(text) {
		return mention{}, false
	}
	start := strings.LastIndexFunc(text[:caret], unicode.IsSpace)
	if start < 0 {
		start = 0
	} else {
		_, size := utf8.DecodeRuneInString(text[start:])
		start += size
	}
	end := strings.IndexFunc(text[caret:], unicode.IsSpace)
	if end < 0 {
		end = len(text)
	} else {
		end += caret
	}
	if start >= end || text[start] != '@' {
		return mention{}, false
	}
	return mention{span: textinput.Range{Start: start, End: end}, query: text[start+1 : end]}, true
}

func parseMentionQuery(query string) mentionSpec {
	base, suffix := splitLineRangeSuffix(query)
	folderOnly := strings.HasSuffix(base, "/")
	wantSymbols := base != "" && !folderOnly && suffix == ""
	return mentionSpec{
		raw:         query,
		fileQuery:   base,
		lineSuffix:  suffix,
		folderOnly:  folderOnly,
		wantSymbols: wantSymbols,
	}
}

func splitLineRangeSuffix(query string) (base, suffix string) {
	colon := strings.LastIndexByte(query, ':')
	if colon <= 0 {
		return query, ""
	}
	cand := query[colon+1:]
	if !isLineRangeToken(cand) {
		return query, ""
	}
	return query[:colon], ":" + cand
}

func isLineRangeToken(s string) bool {
	if s == "" {
		return false
	}
	trimmed := strings.TrimPrefix(s, "L")
	a, b, hasDash := strings.Cut(trimmed, "-")
	if !isPositiveInt(a) {
		return false
	}
	if !hasDash {
		return true
	}
	return isPositiveInt(strings.TrimPrefix(b, "L"))
}

func isPositiveInt(s string) bool {
	if s == "" {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func insertedPath(target string) string {
	return "@" + target + " "
}
