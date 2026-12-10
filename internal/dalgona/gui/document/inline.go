package document

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
	east "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

type inlineContext struct {
	style Style
	link  int
	depth int
	start int
	limit int
}

func (b *builder) inlineProjection(n ast.Node) Projection {
	p := &projector{source: b.source}
	if b.inline(p, n, inlineBlockContext(n, 0)) {
		return p.projection()
	}
	start := b.nodeStart(n)
	b.diagnose(inlineNestingDiagnostic(Span{Start: start, End: start}))
	b.links, b.task = nil, TaskNone
	if bn, ok := n.(ast.BlockNode); ok {
		return b.lineProjection(bn.Source(), 0)
	}
	return Projection{}
}

func inlineBlockContext(n ast.Node, depth int) inlineContext {
	c := inlineContext{depth: depth}
	if bn, ok := n.(ast.BlockNode); ok {
		if srcs := bn.Source(); len(srcs) > 0 {
			c.start = srcs[0].Start
			c.limit = srcs[len(srcs)-1].Stop
		}
	}
	return c
}

func (b *builder) inline(p *projector, n ast.Node, c inlineContext) bool {
	if c.depth > MaxNesting {
		return false
	}
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if !b.inlineNode(p, child, c) {
			return false
		}
	}
	return true
}

func (b *builder) inlineNode(p *projector, n ast.Node, c inlineContext) bool {
	nested := inlineContext{style: c.style, link: c.link, depth: c.depth + 1, start: c.start, limit: c.limit}
	b.styleNested(p, n, c, &nested)
	b.linkNested(p, n, c, &nested)
	if !b.inline(p, n, nested) {
		return false
	}
	if end := linkSyntaxEnd(n); end > b.codeEnd {
		b.codeEnd = end
	}
	return true
}

func linkSyntaxEnd(n ast.Node) int {
	switch n := n.(type) {
	case *ast.Link:
		return inlineTargetEnd(n.Destination, n.Title, n.Reference)
	case *ast.Image:
		return inlineTargetEnd(n.Destination, n.Title, n.Reference)
	default:
		return 0
	}
}

func inlineTargetEnd(dest text.SingleLineValue, title text.MultiLineValue, ref *ast.ReferenceLink) int {
	if ref != nil {
		if !ref.Value.IsOwned() {
			return maxIndexStop(ref.Value.Indices()) + 1
		}
		return 0
	}
	end := 0
	if !dest.IsOwned() && !dest.IsEmpty() {
		end = dest.Index().Stop + 1
	}
	if !title.IsOwned() && !title.IsEmpty() {
		end = max(end, maxIndexStop(title.Indices())+2)
	}
	return end
}

func maxIndexStop(indices []text.Index) int {
	if len(indices) == 0 {
		return 0
	}
	return indices[len(indices)-1].Stop
}

func (b *builder) styleNested(p *projector, n ast.Node, c inlineContext, nested *inlineContext) {
	switch n := n.(type) {
	case *ast.Text:
		b.text(p, n, c)
	case *ast.CodeSpan:
		b.codeSpan(p, n, inlineContext{style: c.style | InlineCode, link: c.link, start: c.start, limit: c.limit})
	case *ast.Emphasis:
		nested.style |= Emphasis
	case *ast.Strong:
		nested.style |= Strong
	case *east.Strikethrough:
		nested.style |= Strikethrough
	}
}

func (b *builder) linkNested(p *projector, n ast.Node, c inlineContext, nested *inlineContext) {
	switch n := n.(type) {
	case *ast.Link:
		b.links = append(b.links, Link{
			Destination: n.Destination.Value(b.raw),
			Title:       n.Title.Value(b.raw),
			Reference:   b.referenceLabel(n.Reference),
		})
		nested.style, nested.link = nested.style|LinkText, len(b.links)
	case *ast.AutoLink:
		b.autoLink(p, n, c)
	case *ast.Image:
		b.image(p, n, c)
		nested.style |= ImageText
	case *ast.RawHTML:
		b.rawHTML(p, n, c)
	case *mathNode:
		b.mathRuns(p, n, c.style|InlineMath, c.link)
	}
}

func taskState(checked bool) Task {
	if checked {
		return TaskDone
	}
	return TaskOpen
}

func (b *builder) referenceLabel(reference *ast.ReferenceLink) string {
	if reference == nil {
		return ""
	}
	return reference.Value.Str(b.raw)
}

func (p *projector) cursor() Span {
	if n := len(p.runs); n > 0 {
		end := p.runs[n-1].Source.End
		return Span{Start: end, End: end}
	}
	return Span{}
}

func (b *builder) text(p *projector, n *ast.Text, c inlineContext) {
	if n.Value.IsOwned() {
		p.add(p.cursor(), n.Value.Value(b.raw), Generated, c.style, c.link)
		b.lineBreak(p, n, p.cursor().End, c)
		return
	}
	idx := n.Value.Index()
	span := Span{Start: idx.Start, End: idx.Stop}
	b.decodeText(p, span, c)
	b.lineBreak(p, n, span.End, c)
}

func (b *builder) lineBreak(p *projector, n *ast.Text, end int, c inlineContext) {
	switch {
	case n.HardLineBreak():
		p.add(b.lineEnding(end), "\n", Break, c.style, c.link)
	case n.SoftLineBreak():
		p.add(b.lineEnding(end), " ", Break, c.style, c.link)
	}
}

func (b *builder) codeSpan(p *projector, n *ast.CodeSpan, c inlineContext) {
	if n.Value.IsOwned() {
		b.ownedCodeSpan(p, n.Value.Value(b.raw), c)
		return
	}
	for _, idx := range trimmedCodeSpanIndices(n.Value, b.raw) {
		b.codeText(p, Span{Start: idx.Start, End: idx.Stop}, c)
	}
}

type codeSpanMatch struct {
	trimmed   Span
	closerEnd int
}

func (b *builder) ownedCodeSpan(p *projector, want string, c inlineContext) {
	from := max(c.start, p.cursor().End, b.codeEnd)
	matched, ok := findOwnedCodeSpan(b.source, from, c.limit, want)
	if !ok {
		p.add(p.cursor(), want, Generated, c.style, c.link)
		return
	}
	b.codeEnd = matched.closerEnd
	b.projectEscapedPipes(p, matched.trimmed, c)
}

func (b *builder) projectEscapedPipes(p *projector, span Span, c inlineContext) {
	start := span.Start
	for i := span.Start; i < span.End-1; i++ {
		if b.source[i] == '\\' && b.source[i+1] == '|' {
			b.codeText(p, Span{Start: start, End: i}, c)
			p.add(Span{Start: i, End: i + 2}, "|", Decoded, c.style, c.link)
			start = i + 2
			i++
		}
	}
	b.codeText(p, Span{Start: start, End: span.End}, c)
}

func findOwnedCodeSpan(source string, from, limit int, want string) (codeSpanMatch, bool) {
	for i := from; i < limit; {
		if source[i] != '`' || hasOddBackslashes(source, from, i) {
			i++
			continue
		}
		opener := backtickRun(source, i, limit)
		innerStart := i + opener
		closer := findClosingBackticks(source, innerStart, limit, opener)
		if closer < 0 {
			i = innerStart
			continue
		}
		start, stop := trimOwnedCodeSpan(source, innerStart, closer)
		if strings.ReplaceAll(source[start:stop], `\|`, `|`) == want {
			return codeSpanMatch{trimmed: Span{Start: start, End: stop}, closerEnd: closer + opener}, true
		}
		i = closer + opener
	}
	return codeSpanMatch{}, false
}

func hasOddBackslashes(source string, from, at int) bool {
	count := 0
	for i := at - 1; i >= from && source[i] == '\\'; i-- {
		count++
	}
	return count%2 != 0
}

func backtickRun(source string, at, limit int) int {
	n := 0
	for at+n < limit && source[at+n] == '`' {
		n++
	}
	return n
}

func findClosingBackticks(source string, from, limit, opener int) int {
	for i := from; i < limit; {
		if source[i] != '`' {
			i++
			continue
		}
		run := backtickRun(source, i, limit)
		if run == opener {
			return i
		}
		i += run
	}
	return -1
}

func trimOwnedCodeSpan(source string, start, stop int) (int, int) {
	if stop-start < 2 || util.IsBlank([]byte(source[start:stop])) {
		return start, stop
	}
	if isCodeSpanSpace(source[start]) && isCodeSpanSpace(source[stop-1]) {
		return start + 1, stop - 1
	}
	return start, stop
}

func trimmedCodeSpanIndices(v text.Value, source []byte) []text.Index {
	indices := v.Indices()
	if !shouldTrimCodeSpanSpaces(indices, source) {
		return indices
	}
	trimmed := slices.Clone(indices)
	last := len(trimmed) - 1
	trimmed[0].Start++
	if trimmed[last].Stop > trimmed[last].Start {
		trimmed[last].Stop--
	}
	return trimmed
}

func shouldTrimCodeSpanSpaces(indices []text.Index, source []byte) bool {
	if len(indices) == 0 {
		return false
	}
	first := source[indices[0].Start:indices[0].Stop]
	last := source[indices[len(indices)-1].Start:indices[len(indices)-1].Stop]
	if !hasOuterCodeSpanSpaces(first, last, len(indices) == 1) {
		return false
	}
	return hasNonBlankIndex(indices, source)
}

func hasOuterCodeSpanSpaces(first, last []byte, single bool) bool {
	if len(first) == 0 || len(last) == 0 {
		return false
	}
	if single && len(first) < 2 {
		return false
	}
	return isCodeSpanSpace(first[0]) && isCodeSpanSpace(last[len(last)-1])
}

func hasNonBlankIndex(indices []text.Index, source []byte) bool {
	for _, idx := range indices {
		if !util.IsBlank(source[idx.Start:idx.Stop]) {
			return true
		}
	}
	return false
}

func isCodeSpanSpace(c byte) bool {
	return c == ' ' || c == '\n'
}

func (b *builder) lineEnding(from int) Span {
	end := strings.IndexByte(b.source[from:], '\n')
	if end < 0 {
		return Span{Start: from, End: from}
	}
	return Span{Start: from, End: from + end + 1}
}

func (b *builder) codeText(p *projector, span Span, c inlineContext) {
	start := span.Start
	for i := span.Start; i < span.End; i++ {
		if b.source[i] != '\n' && b.source[i] != '\r' {
			continue
		}
		end := i + 1
		if b.source[i] == '\r' && end < span.End && b.source[end] == '\n' {
			end++
		}
		p.verbatim(Span{Start: start, End: i}, c.style, c.link)
		p.add(Span{Start: i, End: end}, " ", Break, c.style, c.link)
		start = end
		i = end - 1
	}
	p.verbatim(Span{Start: start, End: span.End}, c.style, c.link)
}

func (b *builder) decodeText(p *projector, span Span, c inlineContext) {
	start := span.Start
	for i := span.Start; i < span.End; {
		width, decoded := decodeAt(b.source[i:span.End])
		if width == 0 {
			i++
			continue
		}
		p.verbatim(Span{Start: start, End: i}, c.style, c.link)
		p.add(Span{Start: i, End: i + width}, decoded, Decoded, c.style, c.link)
		i += width
		start = i
	}
	p.verbatim(Span{Start: start, End: span.End}, c.style, c.link)
}

func decodeAt(s string) (int, string) {
	switch {
	case len(s) >= 2 && s[0] == '\\' && util.IsPunct(s[1]):
		return 2, s[1:2]
	case s[0] == '&':
		return entity(s)
	default:
		return 0, ""
	}
}

func entity(s string) (int, string) {
	end := strings.IndexByte(s, ';')
	if end < 2 || end > 33 {
		return 0, ""
	}
	name := s[1:end]
	if name[0] == '#' {
		return numericEntity(name[1:], end+1)
	}
	for i := range len(name) {
		if !isAlphanumeric(name[i]) {
			return 0, ""
		}
	}
	found, ok := util.LookUpHTML5EntityByName(name)
	if !ok {
		return 0, ""
	}
	return end + 1, string(found.Characters)
}

func numericEntity(digits string, width int) (int, string) {
	base, limit, body := numericBase(digits)
	if body == "" || len(body) > limit {
		return 0, ""
	}
	value, err := strconv.ParseUint(body, base, 32)
	if err != nil {
		return 0, ""
	}
	return width, numericRune(value)
}

func numericBase(digits string) (int, int, string) {
	if digits != "" && (digits[0] == 'x' || digits[0] == 'X') {
		return 16, 6, digits[1:]
	}
	return 10, 7, digits
}

func numericRune(value uint64) string {
	if value == 0 || value > uint64(utf8.MaxRune) {
		return string(utf8.RuneError)
	}
	r := rune(value)
	if !utf8.ValidRune(r) {
		return string(utf8.RuneError)
	}
	return string(r)
}

func isAlphanumeric(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func (b *builder) autoLink(p *projector, n *ast.AutoLink, c inlineContext) {
	b.links = append(b.links, Link{Destination: n.Destination.Value(b.raw)})
	style := c.style | LinkText
	if n.Label.IsOwned() {
		p.add(p.cursor(), n.Label.Value(b.raw), Generated, style, len(b.links))
		return
	}
	idx := n.Label.Index()
	p.verbatim(Span{Start: idx.Start, End: idx.Stop}, style, len(b.links))
}

func (b *builder) image(p *projector, n *ast.Image, c inlineContext) {
	at := n.Pos()
	marker := Span{Start: at, End: at}
	if at >= 0 && strings.HasPrefix(b.source[at:], "![") {
		marker.End = at + 2
	} else {
		marker = p.cursor()
	}
	p.add(marker, "image: ", Generated, c.style|ImageText, c.link)
}

func (b *builder) rawHTML(p *projector, n *ast.RawHTML, c inlineContext) {
	if n.Value.IsOwned() {
		p.add(p.cursor(), n.Value.Value(b.raw), Generated, c.style|RawMarkup, c.link)
		return
	}
	for _, idx := range n.Value.Indices() {
		p.verbatim(Span{Start: idx.Start, End: idx.Stop}, c.style|RawMarkup, c.link)
	}
}

func (b *builder) mathRuns(p *projector, n *mathNode, style Style, link int) {
	spans := make([]Span, 0, len(n.segments))
	for _, segment := range n.segments {
		spans = append(spans, Span{Start: segment.Start, End: segment.Stop})
	}
	for len(spans) > 0 && strings.TrimSpace(b.source[spans[0].Start:spans[0].End]) == "" {
		spans = spans[1:]
	}
	for len(spans) > 0 && strings.TrimSpace(b.source[spans[len(spans)-1].Start:spans[len(spans)-1].End]) == "" {
		spans = spans[:len(spans)-1]
	}
	if len(spans) == 0 {
		return
	}
	first, last := &spans[0], &spans[len(spans)-1]
	first.Start += len(b.source[first.Start:first.End]) - len(strings.TrimLeft(b.source[first.Start:first.End], mathSpace))
	last.End -= len(b.source[last.Start:last.End]) - len(strings.TrimRight(b.source[last.Start:last.End], mathSpace))
	var body strings.Builder
	for _, span := range spans {
		body.WriteString(b.source[span.Start:span.End])
	}
	p.add(n.delimited, body.String(), Formula, style, link)
}

func soleDisplayMath(n ast.Node) (*mathNode, bool) {
	var found *mathNode
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		switch child := child.(type) {
		case *mathNode:
			if found != nil || !child.display {
				return nil, false
			}
			found = child
		case *ast.Text:
			if !child.Value.IsEmpty() {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return found, found != nil
}

func tableRows(n *east.Table) []ast.Node {
	var rows []ast.Node
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		switch child := child.(type) {
		case *east.TableHeader, *east.TableRow:
			rows = append(rows, child)
		case *east.TableBody:
			for row := child.FirstChild(); row != nil; row = row.NextSibling() {
				rows = append(rows, row)
			}
		}
	}
	return rows
}

func (b *builder) tableProjection(n *east.Table) (Projection, []Span, []Alignment) {
	p := &projector{source: b.source}
	var rows []Span
	previous := -1
	for _, row := range tableRows(n) {
		if len(rows) > 0 {
			p.add(Span{Start: previous, End: cellSpan(row.FirstChild(), previous).Start}, "\n", Break, 0, 0)
			rows[len(rows)-1].End = p.text.Len()
		}
		rowStart := p.text.Len()
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			span := cellSpan(cell, previous)
			if cell != row.FirstChild() {
				p.add(Span{Start: previous, End: span.Start}, "\t", separatorKind(previous, span.Start), 0, 0)
			}
			b.codeEnd = 0
			cellCtx := inlineContext{depth: 1, start: span.Start, limit: span.End}
			if !b.inline(p, cell, cellCtx) {
				return b.tableFallback(n)
			}
			previous = span.End
		}
		rows = append(rows, Span{Start: rowStart, End: p.text.Len()})
	}
	return p.projection(), rows, tableAlignments(n)
}

func separatorKind(start, end int) RunKind {
	if end > start {
		return Break
	}
	return Generated
}

func cellSpan(cell ast.Node, previous int) Span {
	if cell == nil {
		return Span{Start: max(previous, 0), End: max(previous, 0)}
	}
	bn, ok := cell.(ast.BlockNode)
	if !ok || len(bn.Source()) == 0 {
		return Span{Start: max(previous, 0), End: max(previous, 0)}
	}
	segment := bn.Source()[0]
	return Span{Start: segment.Start, End: segment.Stop}
}

func (b *builder) tableFallback(n *east.Table) (Projection, []Span, []Alignment) {
	start := b.nodeStart(n)
	b.diagnose(inlineNestingDiagnostic(Span{Start: start, End: start}))
	b.links = nil
	p := &projector{source: b.source}
	lineStart := b.lineStart(b.leafStart(n))
	end := lineStart
	for _, row := range tableRows(n) {
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			end = max(end, cellSpan(cell, end).End)
		}
	}
	p.verbatim(Span{Start: lineStart, End: end}, 0, 0)
	projection := p.projection()
	rows, _ := rowsOf(KindCode, projection.Text)
	return projection, rows, tableAlignments(n)
}

func tableAlignments(n *east.Table) []Alignment {
	header, ok := n.FirstChild().(*east.TableHeader)
	if !ok {
		return nil
	}
	out := make([]Alignment, 0, header.ChildCount())
	for cell := header.FirstChild(); cell != nil; cell = cell.NextSibling() {
		tc, ok := cell.(*east.TableCell)
		if !ok {
			out = append(out, AlignNone)
			continue
		}
		out = append(out, mapAlignment(tc.Alignment))
	}
	return out
}

func mapAlignment(a east.Alignment) Alignment {
	switch a {
	case east.AlignLeft:
		return AlignLeft
	case east.AlignCenter:
		return AlignCenter
	case east.AlignRight:
		return AlignRight
	case east.AlignNone:
		return AlignNone
	}
	return AlignNone
}
