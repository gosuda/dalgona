package tui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	tabStop = 8
	nbsp    = '\u00a0'
)

func (s *screenState) expand(text string) string {
	return s.expandFrom(text, 0)
}

func (s *screenState) expandDisplay(text string) string {
	return s.expandFrom(displayText(text), 0)
}

func hasJoiningJamo(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return r >= 0x1160 && r <= 0x11ff || r >= 0xd7b0 && r <= 0xd7fb }) >= 0
}

func (s *screenState) measure(text string) int {
	if s.method == ansi.GraphemeWidth || !hasJoiningJamo(text) {
		return s.method.StringWidth(text)
	}
	cells := 0
	for text != "" {
		seq, width := s.step(text)
		cells += width
		text = text[len(seq):]
	}
	return cells
}

func (s *screenState) expandFrom(text string, col int) string {
	if strings.IndexByte(text, '\t') < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text) + tabStop)
	for text != "" {
		i := strings.IndexAny(text, "\t\n")
		if i < 0 {
			out.WriteString(text)
			break
		}
		col += s.measure(text[:i])
		out.WriteString(text[:i])
		if text[i] == '\n' {
			out.WriteByte('\n')
			col = 0
		} else {
			pad := tabStop - col%tabStop
			out.WriteString(strings.Repeat(" ", pad))
			col += pad
		}
		text = text[i+1:]
	}
	return out.String()
}

func (s *screenState) cells(text string) int {
	return s.cellsFrom(text, 0)
}

func (s *screenState) cellsFrom(text string, col int) int {
	return s.measure(s.expandFrom(text, col))
}

type fittedText struct {
	text    string
	kept    int
	omitted string
}

func (s *screenState) fit(text string, n int) string {
	return s.fitText(text, n).text
}

func (s *screenState) fitText(text string, n int) fittedText {
	head := s.expand(s.head(text, n))
	if len(head) <= n {
		return fittedText{text: head}
	}
	if n < 3 {
		return s.clip(head, n, "")
	}
	return s.clip(head, n, "...")
}

func (s *screenState) head(text string, n int) string {
	for bound := max(n, 0)*8 + 64; ; bound *= 2 {
		head := plainPrefix(text, bound)
		if len(head) == len(text) || s.cells(head) > n {
			return head
		}
	}
}

func (s *screenState) fitSuffix(text string, room int) string {
	excess := s.cells(text) - room
	if excess <= 0 {
		return text
	}
	for skip := excess + 3; skip > 0 && text != ""; {
		seq, width := s.step(text)
		text = text[len(seq):]
		skip -= width
	}
	return "..." + text
}

func (s *screenState) truncate(text string, n int, tail string) string {
	return s.clip(text, n, tail).text
}

func (s *screenState) clip(text string, n int, tail string) fittedText {
	if s.measure(text) <= n {
		return fittedText{text: text}
	}
	keep := n - s.measure(tail)
	var out strings.Builder
	used := 0
	var result fittedText
	for text != "" {
		seq, width := s.step(text)
		text = text[len(seq):]
		if result.omitted != "" && !strings.HasPrefix(seq, "\x1b") {
			continue
		}
		if result.omitted == "" && width > 0 && used+width > keep {
			result.kept, result.omitted = out.Len(), seq
			out.WriteString(tail)
			continue
		}
		used += width
		out.WriteString(seq)
	}
	result.text = out.String()
	return result
}

func (s *screenState) step(text string) (string, int) {
	if isDisplayEscape(text) {
		return text[:8], s.method.StringWidth(text[:8])
	}
	if c := text[0]; c >= ' ' && c < 0x7f || c >= 0xc0 {
		return s.clusterStep(text)
	}
	seq, _, _, _ := s.method.DecodeSequenceInString(text, 0, nil)
	if seq == "" {
		return text[:1], 0
	}
	return seq, 0
}

func (s *screenState) clusterStep(text string) (string, int) {
	if cluster, width := ansi.FirstGraphemeCluster(text, s.method); cluster != "" {
		if len(cluster) >= 3 && s.method == ansi.WcWidth && hasJoiningJamo(cluster) {
			width = ansi.GraphemeWidth.StringWidth(cluster)
		}
		return cluster, width
	}
	return text[:1], 0
}

func plainPrefix(text string, bound int) string {
	if len(text) <= bound || strings.IndexByte(text, '\x1b') >= 0 {
		return text
	}
	for bound > 0 && !utf8.RuneStart(text[bound]) {
		bound--
	}
	return text[:bound]
}

type breakSpace uint8

const (
	plainSpace breakSpace = iota
	editorSpaceCluster
)

func (space breakSpace) drops(seq string) bool {
	r, size := utf8.DecodeRuneInString(seq)
	return unicode.IsSpace(r) && r != nbsp && (size == len(seq) || space == editorSpaceCluster)
}

func (s *screenState) wrap(text string, n int) []string {
	return s.wrapExpanded(s.expand(text), n, plainSpace)
}

func (s *screenState) wrapExpanded(text string, n int, space breakSpace) []string {
	if n < 1 {
		return strings.Split(s.method.Wrap(text, n, ""), "\n")
	}
	wrap := s.wrapLine
	if strings.Contains(text, "<U+") || s.method == ansi.WcWidth && hasJoiningJamo(text) {
		wrap = s.greedyRows
	}
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		rows = append(rows, wrap(line, n, space)...)
	}
	return rows
}

func isDisplayEscape(text string) bool {
	if !hasDisplayPrefix(text) {
		return false
	}
	for i := 3; i < 7; i++ {
		if !isDisplayHexDigit(text[i]) {
			return false
		}
	}
	return true
}

func hasDisplayPrefix(text string) bool {
	return len(text) >= 8 && text[0] == '<' && text[1] == 'U' && text[2] == '+' && text[7] == '>'
}

func isDisplayHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'F'
}

func (s *screenState) wrapLine(line string, n int, space breakSpace) []string {
	if fitsWhole(line, n) {
		return []string{line}
	}
	rows := strings.Split(s.method.Wrap(line, n, ""), "\n")
	if s.rowsFit(rows, n) && s.rowsKeep(line, rows) {
		return rows
	}
	return s.greedyRows(line, n, space)
}

func fitsWhole(line string, n int) bool {
	if len(line) > n {
		return false
	}
	for i := 0; i < len(line); i++ {
		if c := line[i]; c < ' ' || c > '~' {
			return false
		}
	}
	return true
}

func (s *screenState) rowsFit(rows []string, n int) bool {
	for i, row := range rows {
		if s.measure(row) > n {
			return false
		}
		if i > 0 && row != "" && s.startsInsideCluster(row) {
			return false
		}
	}
	return true
}

func (s *screenState) rowsKeep(line string, rows []string) bool {
	pos := 0
	for _, row := range rows {
		start := s.rowStart(line, pos, row)
		if !strings.HasPrefix(line[start:], row) || strings.TrimSpace(line[pos:start]) != "" {
			return false
		}
		pos = start + len(row)
	}
	return strings.TrimSpace(line[pos:]) == ""
}

func (s *screenState) startsInsideCluster(row string) bool {
	seq, width := s.step(row)
	return width == 0 && !strings.HasPrefix(seq, "\x1b")
}

type rowBuilder struct {
	rows   []string
	row    strings.Builder
	space  strings.Builder
	word   strings.Builder
	rowW   int
	spaceW int
	wordW  int
	limit  int
}

func (b *rowBuilder) flush() {
	b.rows = append(b.rows, b.row.String())
	b.row.Reset()
	b.rowW = 0
}

func (b *rowBuilder) place() {
	if b.word.Len() == 0 {
		return
	}
	fits := b.rowW+b.spaceW+b.wordW <= b.limit
	switch {
	case b.rowW > 0 && !fits:
		b.flush()
	case fits:
		b.row.WriteString(b.space.String())
		b.rowW += b.spaceW
	}
	b.row.WriteString(b.word.String())
	b.rowW += b.wordW
	b.space.Reset()
	b.spaceW = 0
	b.word.Reset()
	b.wordW = 0
}

func (b *rowBuilder) breakWord() {
	if b.rowW > 0 {
		b.flush()
	}
	b.row.WriteString(b.word.String())
	b.rowW = b.wordW
	b.flush()
	b.space.Reset()
	b.spaceW = 0
	b.word.Reset()
	b.wordW = 0
}

func (s *screenState) greedyRows(line string, n int, space breakSpace) []string {
	b := rowBuilder{limit: n}
	for line != "" {
		seq, width := s.step(line)
		line = line[len(seq):]
		if space.drops(seq) {
			b.place()
			b.space.WriteString(seq)
			b.spaceW += width
			continue
		}
		if b.wordW > 0 && b.wordW+width > n {
			b.breakWord()
		}
		b.word.WriteString(seq)
		b.wordW += width
	}
	b.place()
	if b.row.Len() > 0 || len(b.rows) == 0 {
		b.flush()
	}
	return b.rows
}

type byteRange struct {
	start, end, col int
}

func (s *screenState) wrapRanges(text string, n int) []byteRange {
	flat := s.expandDisplay(text)
	parts := s.wrapExpanded(flat, n, editorSpaceCluster)
	ranges := make([]byteRange, len(parts))
	walk := sourceWalk{screen: s, text: text}
	pos := 0
	for i, part := range parts {
		pos = s.rowStart(flat, pos, part)
		start := walk.advance(pos)
		col := walk.col
		pos = min(pos+len(part), len(flat))
		ranges[i] = byteRange{start: start, end: walk.advance(pos), col: col}
	}
	return ranges
}

func (s *screenState) rowStart(flat string, pos int, part string) int {
	for at := pos; ; {
		if strings.HasPrefix(flat[at:], part) {
			return at
		}
		next := s.skipSpace(flat, at)
		if next == at {
			return pos
		}
		at = next
	}
}

func (s *screenState) skipSpace(text string, pos int) int {
	if pos >= len(text) {
		return pos
	}
	r, _ := utf8.DecodeRuneInString(text[pos:])
	if !unicode.IsSpace(r) {
		return pos
	}
	cluster, _ := ansi.FirstGraphemeCluster(text[pos:], s.method)
	return pos + len(cluster)
}

func printableASCII(text string, at int) bool {
	b := text[at]
	if b < ' ' || b > '~' {
		return false
	}
	return at+1 == len(text) || text[at+1] < utf8.RuneSelf
}

type sourceWalk struct {
	screen *screenState
	text   string
	at     int
	flat   int
	col    int
}

func (w *sourceWalk) advance(flat int) int {
	for w.flat < flat && w.at < len(w.text) {
		if printableASCII(w.text, w.at) {
			w.at++
			w.flat++
			w.col++
			continue
		}
		size, _ := textinput.NextClusterBoundary(w.text[w.at:], 0)
		cluster := w.text[w.at : w.at+size]
		if cluster == "\t" {
			pad := tabStop - w.col%tabStop
			w.flat += pad
			w.col += pad
			w.at++
			continue
		}
		shown := controlDisplay(cluster)
		w.flat += len(shown)
		w.col += w.screen.measure(shown)
		w.at += len(cluster)
	}
	return w.at
}
