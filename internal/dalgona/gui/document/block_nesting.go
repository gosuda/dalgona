package document

import (
	"bytes"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	east "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

func cjkNeighbor(r rune) bool {
	return unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo) || r >= 0x3000 && r <= 0x303f || r >= 0xff01 && r <= 0xffef
}

func parseEmphasis(block text.Reader, minimum int, processor parser.DelimiterProcessor, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	after, _ := utf8.DecodeRune(bytes.TrimLeft(line, "*"))
	if line[0] == '*' && (cjkNeighbor(block.PrecedingCharacter()) || cjkNeighbor(after)) {
		return parser.ParseDelimiterSimple(block, minimum, processor, pc)
	}
	return parser.ParseDelimiter(block, minimum, processor, pc)
}

type doubleTilde struct{}

func (doubleTilde) Trigger() []byte { return []byte{'~'} }

func (doubleTilde) IsDelimiter(b byte) bool { return b == '~' }

func (doubleTilde) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Char == closer.Char
}

func (doubleTilde) OnMatch(int) ast.Node { return east.NewStrikethrough() }

func (s doubleTilde) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if block.PrecedingCharacter() == '~' || bytes.HasPrefix(line, []byte("~~~")) {
		return nil
	}
	return parser.ParseDelimiter(block, 2, s, pc)
}

func newMarkdownParser() parser.Parser {
	blocks := []util.PrioritizedValue[parser.BlockParser]{
		util.Prioritized[parser.BlockParser](depthLimitedList{BlockParser: parser.NewListParser()}, 300),
		util.Prioritized[parser.BlockParser](depthLimitedContainer{BlockParser: parser.NewListItemParser()}, 400),
		util.Prioritized[parser.BlockParser](depthLimitedContainer{BlockParser: parser.NewBlockquoteParser()}, 800),
	}
	for _, base := range commonMarkLeafParsers() {
		leaf := depthLimitedLeaf{BlockParser: base.Value}
		blocks = append(blocks, util.Prioritized[parser.BlockParser](leaf, base.Priority))
		if !base.Value.CanInterruptParagraph() {
			blocks = append(blocks, util.Prioritized[parser.BlockParser](virtualScopeLeaf{depthLimitedLeaf: leaf}, base.Priority-1))
		}
	}
	return parser.New(
		parser.WithDefaultParsers(false),
		parser.WithBlockParsers(blocks...),
		parser.WithInlineParsers(
			util.Prioritized[parser.InlineParser](scopedTaskList{}, 0),
			util.Prioritized(parser.NewCodeSpanParser(), 100),
			util.Prioritized(parser.NewLinkParser(), 200),
			util.Prioritized(parser.NewAutoLinkParser(), 300),
			util.Prioritized(parser.NewRawHTMLParser(), 400),
			util.Prioritized(parser.NewEmphasisParser(parser.WithParseDelimiterFunc(parseEmphasis)), 500),
			util.Prioritized[parser.InlineParser](doubleTilde{}, 500),
		),
		parser.WithParagraphTransformers(
			util.Prioritized(parser.LinkReferenceParagraphTransformer, 100),
		),
		parser.WithExtensions(
			extension.NewLinkifyParser(),
			extension.NewTableParser(),
			mathExtension{},
		),
	)
}

func commonMarkLeafParsers() []util.PrioritizedValue[parser.BlockParser] {
	return []util.PrioritizedValue[parser.BlockParser]{
		util.Prioritized(parser.NewSetextHeadingParser(), 100),
		util.Prioritized(parser.NewThematicBreakParser(), 200),
		util.Prioritized(parser.NewCodeBlockParser(), 500),
		util.Prioritized(parser.NewATXHeadingParser(), 600),
		util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
		util.Prioritized(parser.NewHTMLBlockParser(), 900),
		util.Prioritized(parser.NewParagraphParser(), 1000),
	}
}

type depthLimitedList struct{ parser.BlockParser }

func (p depthLimitedList) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if containerDepth(parent) > MaxNesting {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, pc)
}

type depthLimitedContainer struct{ parser.BlockParser }

var (
	collapsedContainersKey = parser.NewContextKey()
	scopedTaskNodesKey     = parser.NewContextKey()
	parsedTasksKey         = parser.NewContextKey()
	kindEmptyListLeaf      = ast.NewNodeKind("EmptyListLeaf")
)

type containerPrefix struct {
	path           containerPath
	lazy           containerPath
	leaf           ast.Node
	empty          *emptyListLeaf
	changed        bool
	opened         bool
	firstTaskChild bool
}

type containerPath struct {
	steps  []int
	quotes []int
}

const quoteStep = 0

type emptyListLeaf struct {
	ast.BaseBlock
	blank bool
}

func newEmptyListLeaf(pos int) *emptyListLeaf {
	n := &emptyListLeaf{}
	n.Init(n)
	n.SetPos(pos)
	return n
}

func (*emptyListLeaf) Kind() ast.NodeKind { return kindEmptyListLeaf }

func (n *emptyListLeaf) Dump(_ []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, nil)
}

func collapsedContainer(pc parser.Context, node ast.Node) *containerPrefix {
	if node == nil {
		return nil
	}
	containers, _ := pc.Get(collapsedContainersKey).(map[ast.Node]*containerPrefix)
	return containers[node]
}

func setCollapsedContainer(pc parser.Context, node ast.Node, prefix *containerPrefix) {
	containers, _ := pc.Get(collapsedContainersKey).(map[ast.Node]*containerPrefix)
	if containers == nil {
		containers = make(map[ast.Node]*containerPrefix)
		pc.Set(collapsedContainersKey, containers)
	}
	containers[node] = prefix
}

func (p depthLimitedContainer) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	depth := containerDepth(parent)
	if depth > MaxNesting {
		return nil, parser.NoChildren
	}
	node, state := p.BlockParser.Open(parent, reader, pc)
	if state&parser.HasChildren == 0 || depth < MaxNesting {
		return node, state
	}
	prefix := &containerPrefix{firstTaskChild: node.Kind() == ast.KindListItem}
	prefix.open(node, reader, nil)
	setCollapsedContainer(pc, node, prefix)
	return node, state
}

func (p depthLimitedContainer) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	state := p.BlockParser.Continue(node, reader, pc)
	if state&parser.Continue == 0 {
		return state
	}
	if prefix := collapsedContainer(pc, node); prefix != nil {
		prefix.continueAt(node, reader, pc.LastOpenedBlock().Node)
	}
	return state
}

func containerDepth(node ast.Node) int {
	depth := 0
	for ; node != nil; node = node.Parent() {
		switch node.Kind() {
		case ast.KindBlockquote, ast.KindListItem:
			depth++
		}
	}
	return depth
}

type depthLimitedLeaf struct{ parser.BlockParser }

func (p depthLimitedLeaf) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	prefix := collapsedContainer(pc, parent)
	if prefix != nil && (prefix.changed || prefix.opened) {
		pc = withoutLastBlock{Context: pc}
	}
	node, state := p.BlockParser.Open(parent, reader, pc)
	if node != nil && prefix != nil {
		prefix.addLeaf(parent, node, pc)
	}
	return node, state
}

type scopedTaskList struct{}

func (scopedTaskList) Trigger() []byte {
	return []byte{'['}
}

func (scopedTaskList) Parse(parent ast.Node, reader text.Reader, pc parser.Context) ast.Node {
	if !eligibleTaskParent(parent, pc) {
		return nil
	}
	tasks, _ := pc.Get(parsedTasksKey).(map[ast.Node]Task)
	if _, parsed := tasks[parent]; parsed {
		return nil
	}
	line, _ := reader.PeekLine()
	value, end, ok := scanTaskCheckbox(line)
	if !ok {
		return nil
	}
	reader.Advance(end)
	if tasks == nil {
		tasks = make(map[ast.Node]Task)
		pc.Set(parsedTasksKey, tasks)
	}
	tasks[parent] = taskState(value == 'x' || value == 'X')
	return parser.Nil
}

func eligibleTaskParent(parent ast.Node, pc parser.Context) bool {
	if parent == nil || parent.HasChildren() {
		return false
	}
	if collapsedContainer(pc, parent.Parent()) != nil {
		nodes, _ := pc.Get(scopedTaskNodesKey).(map[ast.Node]struct{})
		_, eligible := nodes[parent]
		return eligible
	}
	owner := parent.Parent()
	if owner == nil || owner.FirstChild() != parent {
		return false
	}
	_, isListItem := owner.(*ast.ListItem)
	return isListItem
}

func scanTaskCheckbox(line []byte) (byte, int, bool) {
	if len(line) < 3 || line[0] != '[' || line[2] != ']' {
		return 0, 0, false
	}
	value := line[1]
	if !util.IsSpace(value) && value != 'x' && value != 'X' {
		return 0, 0, false
	}
	end := 3
	for end < len(line) && util.IsSpace(line[end]) {
		end++
	}
	return value, end, true
}

func (p *containerPrefix) addLeaf(parent, child ast.Node, pc parser.Context) {
	p.fillEmpty(parent)
	transferScopedTask(parent, child, pc)
	if !p.firstTaskChild {
		return
	}
	p.firstTaskChild = false
	if isRawBlock(child) {
		return
	}
	nodes, _ := pc.Get(scopedTaskNodesKey).(map[ast.Node]struct{})
	if nodes == nil {
		nodes = make(map[ast.Node]struct{})
		pc.Set(scopedTaskNodesKey, nodes)
	}
	nodes[child] = struct{}{}
}

func transferScopedTask(parent, child ast.Node, pc parser.Context) {
	h, ok := child.(*ast.Heading)
	if !ok || h.HeadingKind != ast.HeadingKindSetext {
		return
	}
	prev := parent.LastChild()
	if prev == nil {
		return
	}
	nodes, _ := pc.Get(scopedTaskNodesKey).(map[ast.Node]struct{})
	if _, ok := nodes[prev]; ok {
		delete(nodes, prev)
		nodes[child] = struct{}{}
	}
}

func isRawBlock(node ast.Node) bool {
	switch node.Kind() {
	case ast.KindCodeBlock, ast.KindHTMLBlock, ast.KindLinkReferenceDefinition:
		return true
	default:
		return false
	}
}

func (p depthLimitedLeaf) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	if prefix := collapsedContainer(pc, node.Parent()); prefix != nil && prefix.changed && !ast.IsParagraph(node) {
		return parser.Close
	}
	return p.BlockParser.Continue(node, reader, pc)
}

type virtualScopeLeaf struct{ depthLimitedLeaf }

func (virtualScopeLeaf) CanInterruptParagraph() bool { return true }

func (p virtualScopeLeaf) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if prefix := collapsedContainer(pc, parent); prefix != nil && prefix.opened {
		return p.depthLimitedLeaf.Open(parent, reader, pc)
	}
	return nil, parser.NoChildren
}

type withoutLastBlock struct{ parser.Context }

func (withoutLastBlock) LastOpenedBlock() parser.Block { return parser.Block{} }

func (p *containerPrefix) continueAt(node ast.Node, reader text.Reader, leaf ast.Node) {
	if ast.IsParagraph(leaf) && p.leaf == leaf {
		p.path = p.lazy
	}
	p.lazy, p.leaf, p.opened = containerPath{}, nil, false
	matched, quotes := p.match(reader)
	p.changed = matched < len(p.path.steps)
	if p.changed {
		p.lazy, p.leaf = p.path, leaf
		p.path = containerPath{steps: p.path.steps[:matched:matched], quotes: p.path.quotes[:quotes:quotes]}
		p.empty = nil
		p.firstTaskChild = false
	} else if staysRaw(node, leaf) {
		return
	}
	if p.changed {
		leaf = nil
	}
	p.open(node, reader, leaf)
	p.changed = p.changed || p.opened
}

func staysRaw(container, leaf ast.Node) bool {
	if leaf == nil || leaf.Parent() != container {
		return false
	}
	if cb, ok := leaf.(*ast.CodeBlock); ok {
		return cb.CodeBlockKind == ast.CodeBlockKindFenced
	}
	return leaf.Kind() == ast.KindHTMLBlock
}

func (p *containerPrefix) fillEmpty(parent ast.Node) {
	if p.empty != nil {
		parent.RemoveChild(p.empty)
		p.empty = nil
	}
}

func (p *containerPrefix) open(node ast.Node, reader text.Reader, previous ast.Node) {
	line := newContainerLine(reader)
	rule := thematicSuffix(line.bytes)
	for {
		next := line
		marker, ok := next.open(rule)
		if !ok || !p.opened && ast.IsParagraph(previous) && !marker.interrupts {
			break
		}
		line = next
		p.opened = true
		p.fillEmpty(node)
		p.firstTaskChild = marker.indent != quoteStep
		if marker.indent == quoteStep {
			p.path.quotes = append(p.path.quotes, len(p.path.steps))
		}
		p.path.steps = append(p.path.steps, marker.indent)
		if marker.empty {
			_, pos := reader.Position()
			p.empty = newEmptyListLeaf(pos.Start + line.at - pos.Padding)
			node.AppendChild(p.empty)
			break
		}
	}
	line.advance(reader)
}

func (p *containerPrefix) match(reader text.Reader) (int, int) {
	stop := len(p.path.steps)
	if p.empty != nil && p.empty.blank {
		stop--
	}
	matched, quotes, blank := p.path.match(reader, stop)
	if blank && p.empty != nil {
		p.empty.blank = true
	}
	return matched, quotes
}

func (p containerPath) match(reader text.Reader, stop int) (int, int, bool) {
	if len(p.steps) == 0 {
		return 0, 0, false
	}
	line := newContainerLine(reader)
	blank := trailingBlankStart(line.bytes)
	matched, quotes := 0, 0
	for _, indent := range p.steps {
		if indent != quoteStep && line.at >= blank {
			line.advance(reader)
			reader.AdvanceToEOL()
			return p.nextQuote(quotes), quotes, true
		}
		if matched == stop || !line.continues(indent) {
			break
		}
		matched++
		if indent == quoteStep {
			quotes++
		}
	}
	line.advance(reader)
	return matched, quotes, false
}

func (p containerPath) nextQuote(quotes int) int {
	if quotes < len(p.quotes) {
		return p.quotes[quotes]
	}
	return len(p.steps)
}

func trailingBlankStart(line []byte) int {
	end := len(line)
	for end > 0 && util.IsSpace(line[end-1]) {
		end--
	}
	return end
}

type containerLine struct {
	bytes   []byte
	at      int
	column  int
	padding int
}

func newContainerLine(reader text.Reader) containerLine {
	line, _ := reader.PeekLine()
	return containerLine{bytes: line, column: reader.LineOffset()}
}

func (l *containerLine) advance(reader text.Reader) {
	if l.at > 0 {
		reader.AdvanceAndSetPadding(l.at, l.padding)
	}
}

type containerMarker struct {
	indent     int
	interrupts bool
	empty      bool
}

func (l *containerLine) open(rule int) (containerMarker, bool) {
	if l.quote() {
		return containerMarker{indent: quoteStep, interrupts: true}, true
	}
	width, spaces := l.indent()
	start := l.at + spaces
	if width > 3 || start >= len(l.bytes) || start >= rule || bytes.IndexByte(l.bytes[l.at:start], '\t') >= 0 {
		return containerMarker{}, false
	}
	end := listMarkerEnd(l.bytes, start)
	if end == start {
		return containerMarker{}, false
	}
	rest := l.bytes[end:]
	if util.IsBlank(rest) {
		l.take(end, 0)
		return containerMarker{indent: width + end - start + 1, empty: true}, true
	}
	return containerMarker{
		indent:     l.openList(rest, end, width+end-start),
		interrupts: !util.IsNumeric(l.bytes[start]) || bytes.Equal(bytes.TrimLeft(l.bytes[start:end-1], "0"), []byte("1")),
	}, true
}

func (l *containerLine) indent() (int, int) {
	width, bytes := util.IndentWidth(l.bytes[l.at:], l.column+l.padding)
	return width + l.padding, bytes
}

func (l *containerLine) quote() bool {
	width, spaces := l.indent()
	mark := l.at + spaces
	if width > 3 || mark == len(l.bytes) || l.bytes[mark] != '>' {
		return false
	}
	end := mark + 1
	switch {
	case end < len(l.bytes) && l.bytes[end] == '\t':
		l.take(end+1, util.TabWidth(l.column+width+1)-1)
	case end < len(l.bytes) && l.bytes[end] == ' ':
		l.take(end+1, 0)
	default:
		l.take(end, 0)
	}
	return true
}

func (l *containerLine) openList(rest []byte, end, markerWidth int) int {
	indent, _ := util.IndentWidth(rest, markerWidth)
	if indent > 4 {
		indent = 1
	}
	spaces, padding := util.IndentPosition(rest, markerWidth, indent)
	l.take(end+spaces, padding)
	return markerWidth + indent
}

func (l *containerLine) continues(indent int) bool {
	if indent == quoteStep {
		return l.quote()
	}
	spaces, padding := util.IndentPosition(l.bytes[l.at:], l.column+l.padding, max(0, indent-l.padding))
	if spaces < 0 {
		return false
	}
	l.take(l.at+spaces, padding+max(0, l.padding-indent))
	return true
}

func (l *containerLine) take(end, padding int) {
	l.column += l.padding
	for _, b := range l.bytes[l.at:end] {
		if b == '\t' {
			l.column += util.TabWidth(l.column)
		} else {
			l.column++
		}
	}
	l.column -= padding
	l.at, l.padding = end, padding
}

func listMarkerEnd(line []byte, start int) int {
	end := listMarkerTokenEnd(line, start)
	if end == len(line) {
		return end
	}
	switch line[end] {
	case ' ', '\t', '\n':
		return end
	default:
		return start
	}
}

func listMarkerTokenEnd(line []byte, start int) int {
	switch line[start] {
	case '-', '*', '+':
		return start + 1
	}
	end := start
	for end < len(line) && end-start < 9 && util.IsNumeric(line[end]) {
		end++
	}
	if end == start || end == len(line) {
		return start
	}
	switch line[end] {
	case '.', ')':
		return end + 1
	}
	return start
}

func thematicSuffix(line []byte) int {
	marker := byte(0)
	start, count := len(line), 0
	for i := len(line) - 1; i >= 0; i-- {
		b := line[i]
		if util.IsSpace(b) {
			continue
		}
		if marker == 0 {
			marker = b
		}
		if b != marker || b != '-' && b != '*' {
			break
		}
		start, count = i, count+1
	}
	if count < 3 {
		return len(line)
	}
	return start
}
