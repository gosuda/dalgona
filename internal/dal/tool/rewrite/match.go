package rewrite

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/syntax"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type span struct {
	start int
	end   int
}

type group struct {
	line  int
	spans map[string]span
}

type edit struct {
	start int
	end   int
	line  int
	text  []byte
}

func groupMatches(captures []syntax.Capture) ([]group, error) {
	var groups []group
	position := map[int]int{}
	for _, c := range captures {
		at, ok := position[c.Match]
		if !ok {
			at = len(groups)
			position[c.Match] = at
			groups = append(groups, group{line: c.Line, spans: map[string]span{}})
		}
		if _, dup := groups[at].spans[c.Name]; dup {
			return nil, fmt.Errorf("rewrite: @%s occurs twice in one match at line %d", c.Name, c.Line)
		}
		groups[at].spans[c.Name] = span{start: c.StartByte, end: c.EndByte}
	}
	return groups, nil
}

func editsOf(path string, src []byte, groups []group, target string, t template) ([]edit, error) {
	edits := make([]edit, 0, len(groups))
	for _, g := range groups {
		s, ok := g.spans[target]
		if !ok {
			return nil, fmt.Errorf("rewrite: target %s is not in the match at line %d", target, g.line)
		}
		if s.start == s.end {
			return nil, fmt.Errorf("rewrite: target %s has zero width at line %d", target, g.line)
		}
		text, err := expand(t, src, g)
		if err != nil {
			return nil, err
		}
		edits = append(edits, edit{start: s.start, end: s.end, line: g.line, text: text})
	}
	slices.SortFunc(edits, func(a, b edit) int {
		if c := cmp.Compare(a.start, b.start); c != 0 {
			return c
		}
		return cmp.Compare(a.end, b.end)
	})
	for i := 1; i < len(edits); i++ {
		if edits[i-1].end > edits[i].start {
			return nil, fmt.Errorf("rewrite: targets overlap in %s at line %d", path, edits[i].line)
		}
	}
	return edits, nil
}

func apply(src []byte, edits []edit) []byte {
	out := make([]byte, 0, len(src))
	pos := 0
	for _, e := range edits {
		out = append(out, src[pos:e.start]...)
		out = append(out, e.text...)
		pos = e.end
	}
	return append(out, src[pos:]...)
}

type lineSpan struct {
	start int
	end   int
}

type lineBlock struct {
	start int
	end   int
	edits []edit
}

func lineSpans(trimmed []byte) []lineSpan {
	if len(trimmed) == 0 {
		return nil
	}
	var out []lineSpan
	start := 0
	for i, b := range trimmed {
		if b == '\n' {
			out = append(out, lineSpan{start: start, end: i + 1})
			start = i + 1
		}
	}
	if start < len(trimmed) {
		out = append(out, lineSpan{start: start, end: len(trimmed)})
	}
	return out
}

func findLine(lines []lineSpan, offset int) int {
	lo, hi := 0, len(lines)-1
	for lo < hi {
		mid := lo + (hi-lo)/2
		if offset < lines[mid].end {
			hi = mid
			continue
		}
		lo = mid + 1
	}
	return lo
}

func consumesLineBreak(lines []lineSpan, lineRange, edited span, replacement []byte) bool {
	if lineRange.end+1 >= len(lines) || edited.end != lines[lineRange.end].end {
		return false
	}
	if len(replacement) == 0 {
		return edited.start > lines[lineRange.start].start
	}
	return replacement[len(replacement)-1] != '\n'
}

func editLineRange(lines []lineSpan, shift int, e edit) (int, int) {
	start := max(e.start-shift, 0)
	end := max(e.end-shift, start)
	maxOff := lines[len(lines)-1].end - 1
	first := findLine(lines, min(start, maxOff))
	last := first
	if end > start {
		last = findLine(lines, min(end-1, maxOff))
	}
	if consumesLineBreak(lines, span{start: first, end: last}, span{start: start, end: end}, e.text) {
		last++
	}
	return first, last + 1
}

func countTextLines(text []byte) int {
	if len(text) == 0 {
		return 0
	}
	count := bytes.Count(text, []byte{'\n'})
	if text[len(text)-1] != '\n' {
		count++
	}
	return count
}

func blockLines(src []byte, lines []lineSpan, shift int, b lineBlock) int {
	base := shift + lines[b.start].start
	limit := shift + lines[b.end-1].end
	shifted := make([]edit, len(b.edits))
	for i, e := range b.edits {
		shifted[i] = edit{start: max(e.start-base, 0), end: max(e.end-base, 0), text: e.text}
	}
	return countTextLines(apply(src[base:limit], shifted))
}

func splicesOf(src []byte, edits []edit) []snapshot.Splice {
	if len(edits) == 0 {
		return nil
	}
	trimmed, _ := snapshot.TrimBOM(src)
	shift := len(src) - len(trimmed)
	lines := lineSpans(trimmed)
	if len(lines) == 0 {
		after, _ := snapshot.TrimBOM(apply(src, edits))
		return []snapshot.Splice{{Start: 0, End: 0, Inserted: countTextLines(after)}}
	}
	var blocks []lineBlock
	for _, e := range edits {
		start, end := editLineRange(lines, shift, e)
		if len(blocks) > 0 && start < blocks[len(blocks)-1].end {
			last := &blocks[len(blocks)-1]
			last.end = max(last.end, end)
			last.edits = append(last.edits, e)
			continue
		}
		blocks = append(blocks, lineBlock{start: start, end: end, edits: []edit{e}})
	}
	out := make([]snapshot.Splice, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, snapshot.Splice{
			Start:    b.start,
			End:      b.end,
			Inserted: blockLines(src, lines, shift, b),
		})
	}
	return out
}
