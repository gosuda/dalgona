package tui

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	settleDelay     = 3 * time.Second / framesPerSecond
	maxSettledItems = 200
)

const maxReviewEntries = 1000

const (
	verbosityLow    = "low"
	verbosityMedium = "medium"
	verbosityHigh   = "high"
	verbosityFull   = "full"
)

type printedMsg struct{}

type settledMsg struct {
	n int
}

type frameGeometry struct {
	rows      int
	width     int
	height    int
	altScreen bool
}

type entry struct {
	key     string
	title   string
	text    string
	diagram *diagramEntry
}

type liveItem struct {
	rpc.Item
	turnID     string
	pending    []byte
	pendingCtl byte
	text       []byte
	output     []byte
	outputCut  bool
	split      blockSplitter
	blocks     int
	streamTail string
	children   []string
	gapped     bool
}

func (l *liveItem) start(item rpc.Item) {
	if item.Type == rpc.KindCommand && item.Output != "" {
		l.output, l.pending, l.pendingCtl, l.outputCut = nil, nil, controlNone, false
		l.streamCommand([]byte(item.Output))
		item.Output = ""
	}
	l.Item = mergeItem(sanitizeItem(item), l.Item)
}

func (l *liveItem) streamCommand(raw []byte) {
	out := l.appendStream(l.output, raw)
	l.outputCut = l.outputCut || len(out) > streamTailBytes
	l.output = capTailLine(out)
	if len(out) > 2*streamTailBytes {
		l.output = bytes.Clone(l.output)
	}
}

func (l *liveItem) settle(final rpc.Item) rpc.Item {
	if final.Output != "" {
		return mergeItem(final, l.Item)
	}
	if l.pendingCtl == controlNone && l.Type == rpc.KindCommand && len(l.pending) != 0 {
		l.output = appendSanitized(l.output, l.pending)
		l.outputCut = l.outputCut || len(l.output) > streamTailBytes
		l.output = capTailLine(l.output)
	}
	return mergeItem(final, l.snapshot())
}

func (l *liveItem) tail() string {
	if l.Type == rpc.KindAgent {
		return strings.TrimSpace(l.streamTail)
	}
	prefix, stream := l.Text, l.text
	if l.Type == rpc.KindCommand {
		prefix, stream = l.Output, l.output
	}
	last := bytes.TrimRight(capTailLine(stream), "\n")
	if _, suffix, found := bytes.CutLast(last, []byte("\n")); found {
		return string(bytes.TrimSpace(suffix))
	}
	if len(stream) > streamTailBytes || strings.HasSuffix(prefix, "\n") {
		return string(bytes.TrimSpace(last))
	}
	return strings.TrimSpace(capTailString(lastLine(prefix) + string(last)))
}

func capTailLine(line []byte) []byte {
	if len(line) > streamTailBytes {
		line = alignHeadToRune(line[len(line)-streamTailBytes:])
	}
	return line
}

func alignHeadToRune(b []byte) []byte {
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return b
}

func (l *liveItem) snapshot() rpc.Item {
	item := l.Item
	item.Text += string(l.text)
	item.Output += string(l.output)
	if item.Type == rpc.KindCommand && (l.outputCut || l.gapped) {
		item.Text = "Earlier output unavailable"
	}
	return item
}

func (l *liveItem) activity(separator string) string {
	if isAskItem(l.Item) {
		return "Ask"
	}
	tail := l.tail()
	if l.Type != rpc.KindCommand {
		return cmp.Or(tail, activityLabel(l.Item))
	}
	return strings.Join(slices.DeleteFunc([]string{activityLabel(l.Item), tail}, func(s string) bool { return s == "" }), separator)
}

func lastLine(text string) string {
	if _, line, ok := strings.CutLast(strings.TrimRight(text, "\n"), "\n"); ok {
		return strings.TrimSpace(line)
	}
	return strings.TrimSpace(text)
}

func isAskItem(item rpc.Item) bool {
	return item.Type == rpc.KindDynamic && item.Tool == "ask"
}

func isAdvisorItem(item rpc.Item) bool {
	return item.Type == "dynamicToolCall" && item.Tool == "advisor"
}

func (m *model) commit(key string, lines []string) {
	m.commitFull(key, lines, lines)
}

func (m *model) commitFull(key string, lines, full []string) {
	if len(lines) == 0 || !m.keepEntry(key, full) {
		return
	}
	m.queueRows(lines)
}

func (m *model) queueRows(lines []string) {
	m.queueCommit(heldCommit{lines: lines})
}

func (m *model) queueCommit(commit heldCommit) {
	commit.root = m.linkRoot()
	if len(m.out.held) > 0 {
		m.out.held = append(m.out.held, commit)
		return
	}
	m.appendPending(commit)
}

func (m *model) appendPending(commit heldCommit) {
	for _, text := range commit.lines {
		for line := range strings.SplitSeq(text, "\n") {
			m.out.pending = append(m.out.pending, pendingRow{text: line, root: commit.root, summary: commit.summary})
			commit.summary = nil
		}
	}
}

func (m *model) keepEntry(key string, full []string) bool {
	if _, ok := m.out.printed[key]; ok {
		return false
	}
	m.out.printed[key] = struct{}{}
	m.out.entries = append(m.out.entries, newEntry(key, full))
	m.trimEntries()
	if m.review != nil {
		m.settleReviewEntry(key)
	}
	return true
}

const droppedEntryKey = "review:dropped"

func (m *model) trimEntries() {
	if len(m.out.entries) <= maxReviewEntries {
		return
	}
	kept := m.out.entries
	if kept[0].key == droppedEntryKey {
		kept = kept[1:]
	}
	cut := len(kept) - maxReviewEntries + 1
	m.out.dropped += cut
	notice := newEntry(droppedEntryKey, []string{rowGutter + pluralText(m.out.dropped, "older item") + " dropped from the review; it keeps the newest " + strconv.Itoa(maxReviewEntries-1)})
	m.out.entries = append([]entry{notice}, kept[cut:]...)
}

func (s *screenState) level() string {
	return cmp.Or(s.verbosity, verbosityMedium)
}

func (m *model) settleItem(key string, item rpc.Item, children []string) {
	if _, seen := m.out.printed[key]; seen || silentTodo(item) {
		return
	}
	item = sanitizeItem(item)
	if isToolItem(item) {
		m.commitTool(key, item, children)
		return
	}
	printed := m.renderSettled(item, children, m.screen.level())
	full := printed
	if item.Type != rpc.KindAgent && item.Type != rpc.KindUser {
		full = m.renderSettled(item, children, verbosityFull)
	}
	m.commitFull(key, printed, m.withAttachments(item, full))
}

func (m *model) withAttachments(item rpc.Item, lines []string) []string {
	attached := attachmentLines(item, m.iconSet().separator)
	if len(attached) == 0 {
		return lines
	}
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return slices.Concat(lines, attached, []string{""})
}

func attachmentLines(item rpc.Item, separator string) []string {
	var out []string
	for _, image := range item.Images {
		out = append(out, rowGutter+imageText(image, separator))
	}
	if spill := item.Spill; spill != nil {
		out = append(out, rowGutter+"Full output unavailable in this review")
		out = append(out, rowGutter+"full output spilled to "+sanitizeText(spill.Path)+separator+byteText(spill.Bytes)+separator+"sha256 "+sanitizeText(spill.SHA256))
	}
	return out
}

func imageText(image rpc.ItemImage, separator string) string {
	url := image.URL
	if strings.HasPrefix(url, "data:") {
		url = ""
	}
	parts := []string{"image " + cmp.Or(image.Name, image.AltText, "attachment"), image.Mime, byteText(image.Bytes), cmp.Or(image.Path, url)}
	return sanitizeText(strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), separator))
}

func byteText(n int64) string {
	if n == 1 {
		return "1 byte"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

func itemKey(threadID, turnID, itemID string) string {
	return "item:" + itemScope(threadID) + ":" + itemScope(turnID) + ":" + itemID
}

func itemScope(id string) string {
	return strings.ReplaceAll(strings.ReplaceAll(id, "%", "%25"), ":", "%3A")
}

func silentTodo(item rpc.Item) bool {
	return item.Type == "dynamicToolCall" && item.Tool == "todo" && item.Status == "completed"
}

type askRecord struct {
	count      int
	resolution string
}

func (m *model) noteAskResolution(card *questionCard, resolution string) {
	p := card.params
	key := itemKey(card.threadID, p.TurnID, p.ItemID)
	if _, printed := m.out.printed[key]; printed || card.threadID != m.thread.id || m.otherTurn(p.TurnID) {
		return
	}
	if m.live.asks == nil {
		m.live.asks = make(map[string]askRecord)
	}
	m.live.asks[key] = askRecord{len(p.Questions), resolution}
}

func (m *model) askFact(key string) askRecord {
	if fact, ok := m.live.asks[key]; ok {
		return fact
	}
	for _, open := range m.approvals {
		card := open.card
		if card != nil && key == itemKey(card.threadID, card.params.TurnID, card.params.ItemID) {
			return askRecord{count: len(card.params.Questions)}
		}
	}
	return askRecord{}
}

func (m *model) askRow(key string, item rpc.Item) row {
	fact := m.askFact(key)
	r := row{label: "Ask", state: item.Status}
	if statusWords[item.Status] == "" {
		r.state = "Unknown"
	}
	if fact.count > 0 {
		r.subject = pluralText(fact.count, "question")
		if fact.resolution == "" && item.Status == rpc.StatusInProgress {
			r.state = "awaitingApproval"
		}
	}
	switch fact.resolution {
	case "answered":
		r.subject += m.iconSet().separator + "answered"
	case "cancelled":
		r.subject += m.iconSet().separator + "dismissed"
	case "interrupted", "timedOut", "declined":
		r.state = fact.resolution
	}
	return r
}

func pluralText(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

func newEntry(key string, lines []string) entry {
	text := strings.Join(lines, "\n")
	return entry{key: key, title: entryTitle(text), text: text}
}

func entryTitle(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(ansi.Strip(first))
}

func (m *model) settle() tea.Cmd {
	anchor := m.anchorState()
	if anchor.yielded && !m.turnOpen() {
		anchor.yielded, anchor.needed = false, true
	}
	geometry := m.currentGeometry()
	if geometry == m.out.geometry {
		return nil
	}
	anchor.yielded = m.yieldsDock(geometry)
	anchor.fitReserve(m.out.geometry, geometry)
	anchor.needed = anchor.needed || !anchor.yielded
	m.out.geometry = geometry
	return m.armSettle()
}

func (m *model) armSettle() tea.Cmd {
	m.out.settling = true
	m.out.settleN++
	n := m.out.settleN
	return tea.Tick(settleDelay, func(time.Time) tea.Msg { return settledMsg{n: n} })
}

func (m *model) currentGeometry() frameGeometry {
	view := m.rawFrame()
	return frameGeometry{
		rows:      lineCount(view.Content),
		width:     m.screen.width,
		height:    m.screen.height,
		altScreen: view.AltScreen,
	}
}

func lineCount(content string) int {
	if content == "" {
		return 0
	}
	return strings.Count(content, "\n") + 1
}

func (m *model) printBlocked() bool {
	if m.out.printing || m.out.settling || m.anchorState().moving || m.review != nil || len(m.out.pending) == 0 {
		return true
	}
	return m.screen.height < 2 && !m.leaving
}

func (m *model) drain() tea.Cmd {
	if m.printBlocked() {
		return nil
	}
	bound := m.screen.height - len(m.dockLines())
	if bound < 1 {
		return nil
	}
	if m.out.started || len(m.out.pending) > 1 {
		m.out.welcomeMark = nil
	}
	text, ok := m.nextChunk(bound)
	if !ok {
		return nil
	}
	m.out.frozen = m.frame()
	m.out.printing = true
	anchor := m.anchorState()
	anchor.prints++
	if anchor.reserve > 0 {
		anchor.reserve = max(0, anchor.reserve-lineCount(text))
	}
	printed := func() tea.Msg { return printedMsg{} }
	return tea.Sequence(tea.Println(text), printed, m.landCaret())
}

func (m *model) nextChunk(bound int) (string, bool) {
	rows := m.takeChunk(bound)
	if len(rows) == 0 {
		return "", false
	}
	if len(rows) == 1 && strings.HasPrefix(rows[0], "\x1b_G") {
		return rows[0], true
	}
	return m.screen.emit(chunkText(rows)), true
}

func (m *model) takeChunk(bound int) []string {
	var rows []string
	width := terminalWidth(m.screen.width)
	for len(m.out.pending) > 0 && len(rows) < bound {
		row := m.out.pending[0]
		if strings.HasPrefix(row.text, "\x1b_G") {
			if len(rows) > 0 {
				return rows
			}
			m.out.pending = m.out.pending[1:]
			return []string{row.text}
		}
		if row.tail != nil && row.tail.width <= width {
			rows = append(rows, row.tail.next(row.text))
			m.out.pending = m.out.pending[1:]
			continue
		}
		rows = append(rows, m.wrapPending(width, bound-len(rows))...)
	}
	return rows
}

func chunkText(rows []string) string {
	text := strings.Join(rows, "\n")
	if text == "" {
		return " "
	}
	return text
}

const (
	reviewPathsShown = 3
	reviewLead       = "review  "
	reviewByPrefix   = "judge:"
	reviewMixed      = "mixed"
)

type reviewAttribution struct {
	by       string
	fallback string
	judges   []rpc.JudgeAttribution
}

func (m *model) renderReviewRow(verdict, summary string, paths []string, attribution reviewAttribution) []string {
	s := &m.screen
	shown := paths
	more := 0
	if len(shown) > reviewPathsShown {
		more = len(shown) - reviewPathsShown
		shown = shown[:reviewPathsShown]
	}
	cleaned := make([]string, len(shown))
	for i, path := range shown {
		cleaned[i] = sanitizeText(path)
	}
	text := reviewLead + sanitizeText(summary)
	if len(cleaned) > 0 {
		text += "  " + strings.Join(cleaned, ", ")
	}
	if more > 0 {
		text += fmt.Sprintf("  +%d more", more)
	}
	lines := slices.Concat(s.wrap(text, max(1, terminalWidth(s.width)-rowLeadCells)), m.reviewAttributionLines(verdict, attribution))
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = rowGutter + reviewPaint(s.theme, verdict, line)
	}
	return out
}

func (m *model) reviewAttributionLines(verdict string, attribution reviewAttribution) []string {
	text := reviewAttributionText(verdict, attribution)
	if text == "" {
		return nil
	}
	s := &m.screen
	width := max(1, terminalWidth(s.width)-rowLeadCells)
	indent := strings.Repeat(" ", min(len(reviewLead), width-1))
	lines := s.wrap(text, width-len(indent))
	for i, line := range lines {
		lines[i] = indent + line
	}
	return lines
}

func reviewAttributionText(verdict string, attribution reviewAttribution) string {
	models := strings.Join(answeringModels(attribution), ", ")
	if models == "" {
		return ""
	}
	text := "judged by " + models
	if verdict == "error" {
		text = "judge failed: " + models
	}
	if fallback := singleLine(attribution.fallback); fallback != "" {
		text += " (fallback from " + fallback + ")"
	}
	return text
}

func answeringModels(attribution reviewAttribution) []string {
	var models []string
	for _, by := range attributionBys(attribution) {
		model := singleLine(answeringModel(by))
		if model != "" && !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	return models
}

func attributionBys(attribution reviewAttribution) []string {
	bys := []string{attribution.by}
	for _, judge := range attribution.judges {
		bys = append(bys, judge.By)
	}
	return bys
}

func answeringModel(by string) string {
	model, ok := strings.CutPrefix(by, reviewByPrefix)
	if !ok || model == reviewMixed {
		return ""
	}
	return model
}

func singleLine(text string) string {
	return strings.Join(strings.Fields(sanitizeText(text)), " ")
}

func reviewPaint(t theme, verdict, line string) string {
	switch verdict {
	case "error":
		return t.paintBold(roleFailedText, line)
	case "flagged":
		return t.paint(roleWarningText, line)
	}
	return t.paint(roleDim, line)
}

func (m *model) printReview(key, verdict, summary string, paths []string, attribution reviewAttribution) {
	if verdict == "clean" || (verdict == "uncertain" && m.screen.level() != verbosityHigh) {
		return
	}
	m.commit(key, append(m.renderReviewRow(verdict, summary, paths, attribution), ""))
}

func (m *model) renderAdvisorCard(advisor, severity, note string) []string {
	advisor, severity, note = sanitizeText(advisor), sanitizeText(severity), sanitizeText(note)
	label := "advisor"
	if advisor != "" && advisor != label {
		label += " " + advisor
	}
	return append(m.gutterRows(label+m.iconSet().separator+severity+": "+note, m.dimText), "")
}

const rowGutter = "  "

func (m *model) gutterRows(text string, paint func(string) string) []string {
	var out []string
	for _, line := range textLines(text) {
		for _, part := range m.screen.wrap(line, max(1, terminalWidth(m.screen.width)-rowLeadCells)) {
			if paint != nil {
				part = paint(part)
			}
			out = append(out, strings.TrimRight(rowGutter+part, " "))
		}
	}
	return out
}

func (m *model) codeRows(text string, paint func(string) string) []string {
	var out []string
	for _, line := range textLines(text) {
		for _, part := range m.screen.wrap(line, max(1, terminalWidth(m.screen.width)-rowLeadCells)) {
			if paint != nil {
				part = paint(part)
			}
			out = append(out, rowGutter+part)
		}
	}
	return out
}

func (m *model) dimText(text string) string {
	return m.screen.theme.paint(roleDim, text)
}

func (m *model) subtleText(text string) string {
	return m.screen.theme.paintSubtle(text)
}

func (m *model) fenceInfoText(text string) string {
	if !m.screen.theme.known {
		return text
	}
	return m.screen.theme.paint(roleDim, text)
}

func (m *model) openFenceRows(text string) []string {
	width := max(1, terminalWidth(m.screen.width)-rowLeadCells)
	var out []string
	for _, line := range textLines(text) {
		out = append(out, m.wrapOpenFenceLine(line, width)...)
	}
	return out
}

func (m *model) wrapOpenFenceLine(line string, width int) []string {
	marker, ok := fenceOpener(line)
	if !ok {
		return m.codeRows(line, m.subtleText)
	}
	need := len(marker)
	var out []string
	for i, part := range m.screen.wrap(line, width) {
		styled, left := m.paintOpenFencePart(part, marker[0], need, i == 0)
		need = left
		out = append(out, rowGutter+styled)
	}
	return out
}

func fencePrefixLen(part string, ch byte, need int, leadSpaces bool) (int, int) {
	cut := 0
	if leadSpaces {
		cut = len(part) - len(strings.TrimLeft(part, " "))
	}
	for cut < len(part) && need > 0 && part[cut] == ch {
		cut++
		need--
	}
	return cut, need
}

func (m *model) paintOpenFencePart(part string, ch byte, need int, leadSpaces bool) (string, int) {
	if need == 0 {
		return m.fenceInfoText(part), 0
	}
	cut, left := fencePrefixLen(part, ch, need, leadSpaces)
	if cut == 0 {
		return m.fenceInfoText(part), 0
	}
	head := m.subtleText(part[:cut])
	if rest := part[cut:]; rest != "" {
		return head + m.fenceInfoText(rest), left
	}
	return head, left
}

const (
	rowLeadCells     = 2
	rowStateCells    = 9
	rowLeadWidth     = rowLeadCells + rowStateCells
	rowLabelCells    = 20
	rowMetaCells     = 9
	rowDurationCells = 8
	evalTool         = "eval"
	readTool         = "read"
)

type row struct {
	mark      string
	label     string
	subject   string
	state     string
	meta      string
	additions int
	deletions int
	hasCounts bool
	duration  string
	body      []string
	dimBody   bool
	detail    []string

	diagnostic string
	cuts       linkCuts
}

func (m *model) rowHead(r row, cuts *linkCuts) (string, int) {
	s := &m.screen
	width := terminalWidth(s.width)
	if word := statusWords[r.state]; word != "" {
		r.state = word
		if r.mark == "" {
			r.mark = s.iconSet().statusMark(word)
		}
	}
	lead := s.expand(m.rowMark(r.mark) + m.rowState(r.state))
	lead += m.rowLabel(r.label, len(lead), cuts)
	room := max(0, width-s.cells(lead))
	suffix := m.rowSuffix(r, room)
	subjectWidth := max(0, room-s.cells(suffix))
	subject := s.rowSubject(r, subjectWidth, len(lead), cuts)
	if suffix != "" {
		subject = s.pad(subject, subjectWidth)
	}
	head := lead + subject + suffix
	return strings.TrimRight(cuts.fit(s, head, width, 0), " "), subjectWidth
}

func (m *model) renderRow(r row) []string {
	head, subjectWidth := m.rowHead(r, nil)
	out := []string{head}
	if subjectCut(&m.screen, r, subjectWidth) {
		out = append(out, m.bodyRows(r.detail, false)...)
	}
	return append(append(out, m.bodyRows(r.body, r.dimBody)...), "")
}

func subjectCut(s *screenState, r row, width int) bool {
	switch len(r.detail) {
	case 0:
		return false
	case 1:
		return r.detail[0] != r.subject || s.cells(r.subject) > width
	}
	return true
}

var bodyIndent = strings.Repeat(" ", rowLeadWidth)

func (m *model) bodyRows(lines []string, dim bool) []string {
	width := max(1, terminalWidth(m.screen.width)-rowLeadWidth)
	var out []string
	for _, text := range lines {
		out = append(out, m.rowBody(text, rowLeadWidth, width, dim)...)
	}
	return out
}

func (m *model) stateRows(word string, text []string) []string {
	rows := m.bodyRows(text, false)
	if len(rows) == 0 {
		rows = []string{""}
	}
	mark := m.rowMark(m.iconSet().statusMark(word))
	rows[0] = strings.TrimRight(mark+m.rowState(word)+strings.TrimPrefix(rows[0], bodyIndent), " ")
	return rows
}

func (m *model) rowMark(mark string) string {
	if mark == "" {
		return rowGutter
	}
	if m.screen.theme.known {
		mark = m.screen.theme.paintBold(roleText, mark)
	}
	return m.screen.pad(mark, rowLeadCells)
}

func (m *model) rowMeta(r row) string {
	s := &m.screen
	if r.hasCounts {
		return m.rowCounts(r.additions, r.deletions)
	}
	if r.state == "Failed" && strings.HasPrefix(r.meta, "exit ") && r.meta != "exit 0" {
		return s.theme.paintBold(roleFailedText, r.meta)
	}
	return s.theme.paint(roleDim, r.meta)
}

func (m *model) rowCounts(additions, deletions int) string {
	s := &m.screen
	minus := "−"
	if s.iconSet().ascii {
		minus = "-"
	}
	added, removed := "+"+strconv.Itoa(additions), minus+strconv.Itoa(deletions)
	if s.cells(added+" "+removed) > rowMetaCells {
		added, removed = "+"+compactCount(additions), minus+compactCount(deletions)
	}
	if !s.theme.known {
		return s.theme.paint(roleDim, added+" "+removed)
	}
	return s.theme.paintAddedCount(added) + " " + s.theme.paintChange(roleFailedText, removed)
}

func compactCount(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return strconv.Itoa(n/1000) + "k"
}

func (m *model) lineCountText(n int) string {
	text := pluralText(n, "line")
	if m.screen.cells(text) <= rowMetaCells {
		return text
	}
	return compactCount(n) + " lines"
}

func (m *model) renderPrompt(text string) []string {
	s := &m.screen
	bold := sgr(append([]string{"1"}, s.theme.codes(roleText)...))
	lead := s.pad(s.theme.hueText(threadHue(m.thread.id), s.iconSet().prompt), rowLeadCells)
	var out []string
	for _, line := range textLines(text) {
		for _, part := range s.wrap(line, max(1, terminalWidth(s.width)-rowLeadCells)) {
			if part == "" {
				out = append(out, strings.TrimRight(lead, " "))
			} else {
				out = append(out, lead+bold+strings.ReplaceAll(part, reset, reset+bold)+reset)
			}
			lead = strings.Repeat(" ", rowLeadCells)
		}
	}
	return append(out, "")
}

func (m *model) rowBody(text string, indent, width int, dim bool) []string {
	var out []string
	for _, part := range m.screen.wrap(text, width) {
		if part == "" {
			out = append(out, "")
			continue
		}
		if dim && m.screen.theme.known && !strings.Contains(part, "\x1b") {
			part = m.screen.theme.paint(roleDim, part)
		}
		out = append(out, strings.Repeat(" ", indent)+part)
	}
	return out
}

func (m *model) rowLabel(label string, offset int, cuts *linkCuts) string {
	if label == "" {
		return ""
	}
	s := &m.screen
	painted := s.theme.paintBold(roleText, s.head(label, rowLabelCells))
	return cuts.fit(s, painted, rowLabelCells, offset) + " "
}

func (m *model) rowState(word string) string {
	if word == "" {
		return strings.Repeat(" ", rowStateCells)
	}
	return m.screen.pad(m.stateText(word), max(rowStateCells, m.screen.cells(word)+1))
}

func (m *model) stateText(word string) string {
	if word == "Failed" {
		return m.screen.theme.paintBold(roleFailedText, word)
	}
	return m.screen.theme.paint(roleDim, word)
}

var statusWords = map[string]string{
	"completed":        "Done",
	"failed":           "Failed",
	"systemError":      "Failed",
	"declined":         "Declined",
	"inProgress":       "Working",
	"active":           "Working",
	"awaitingApproval": "Waiting",
	"interrupted":      "Stopped",
	"timedOut":         "Timed out",
	"idle":             "Ready",
	"notLoaded":        "Ready",
	"disconnected":     "Offline",
}

func textLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(text, "\n"), "\n")
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

func durationText(ms *int64) string {
	if ms == nil {
		return ""
	}
	return formatElapsed(time.Duration(*ms) * time.Millisecond)
}

func (m *model) thinkingLine(text string) []string {
	lines := textLines(text)
	if len(lines) == 0 {
		return nil
	}
	separator := m.iconSet().separator
	return append(m.gutterRows("Thinking"+separator+pluralText(len(lines), "line")+separator+"ctrl+o", m.dimText), "")
}

func terminalWidth(width int) int {
	return max(1, width-1)
}
