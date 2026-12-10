package tui

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"regexp"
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
	verbosityLow     = "low"
	verbosityMedium  = "medium"
	verbosityHigh    = "high"
	diffPreviewLines = 60
	outputTailLines  = 10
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
	tailBuf    []byte
	tailHead   string
	tailMark   int
	tailSeeded bool
	split      blockSplitter
	blocks     int
	streamTail string
	children   []string
	gapped     bool
}

func (l *liveItem) settle(final rpc.Item) rpc.Item {
	l.Text += string(l.text)
	l.Output += string(l.output)
	return mergeItem(final, l.Item)
}

func (l *liveItem) tail() string {
	switch l.Type {
	case "commandExecution":
		return strings.TrimSpace(l.streamTailLine(l.Output))
	case "agentMessage":
		return strings.TrimSpace(l.streamTail)
	}
	return strings.TrimSpace(l.streamTailLine(l.Text))
}

func (l *liveItem) streamTailLine(prefix string) string {
	if !l.tailSeeded {
		l.tailHead = ""
		if !strings.HasSuffix(prefix, "\n") {
			l.tailHead = capTailString(lastLine(prefix))
		}
		l.tailSeeded = true
	}
	l.syncTail()
	trimmed := bytes.TrimRight(l.tailBuf, "\n")
	if i := bytes.LastIndexByte(trimmed, '\n'); i >= 0 {
		return string(capTailLine(trimmed[i+1:]))
	}
	if len(trimmed) == 0 {
		if len(l.streamed()) > len(l.tailBuf) {
			return ""
		}
		return l.tailHead
	}
	if len(l.streamed()) > len(l.tailBuf) {
		return string(capTailLine(trimmed))
	}
	return capTailString(l.tailHead + string(trimmed))
}

func (l *liveItem) streamed() []byte {
	if l.Type == "commandExecution" {
		return l.output
	}
	return l.text
}

func (l *liveItem) syncTail() {
	stream := l.streamed()
	if len(stream) <= l.tailMark {
		return
	}
	start := l.tailMark
	if len(stream)-start > streamTailBytes {
		start = len(stream) - streamTailBytes
		for start < len(stream) && !utf8.RuneStart(stream[start]) {
			start++
		}
	}
	l.noteTail(stream[start:])
	l.tailMark = len(stream)
}

func (l *liveItem) noteTail(frag []byte) {
	if len(frag) >= streamTailBytes {
		l.tailBuf = append(l.tailBuf[:0], alignHeadToRune(frag[len(frag)-streamTailBytes:])...)
		return
	}
	l.tailBuf = append(l.tailBuf, frag...)
	if len(l.tailBuf) > 2*streamTailBytes {
		keep := alignHeadToRune(l.tailBuf[len(l.tailBuf)-streamTailBytes:])
		l.tailBuf = append(l.tailBuf[:0], keep...)
	}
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

func (l liveItem) snapshot() rpc.Item {
	item := l.Item
	item.Text += string(l.text)
	item.Output += string(l.output)
	return item
}

func (l *liveItem) activity() string {
	tail := l.tail()
	if l.Type != "commandExecution" {
		return cmp.Or(tail, activityLabel(l.Item))
	}
	return strings.Join(slices.DeleteFunc([]string{activityLabel(l.Item), tail}, func(s string) bool { return s == "" }), " · ")
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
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
	if len(m.out.held) > 0 {
		m.out.held = append(m.out.held, heldCommit{lines: lines})
		return
	}
	m.out.pending = append(m.out.pending, lines...)
}

func (m *model) keepEntry(key string, full []string) bool {
	if _, ok := m.out.printed[key]; ok {
		return false
	}
	m.out.printed[key] = struct{}{}
	m.out.entries = append(m.out.entries, newEntry(key, full))
	if extra := len(m.out.entries) - maxReviewEntries; extra > 0 {
		m.out.entries = slices.Clone(m.out.entries[extra:])
	}
	return true
}

func (s *screenState) level() string {
	return cmp.Or(s.verbosity, verbosityMedium)
}

func (m *model) settleItem(key string, item rpc.Item, children []string) {
	if _, seen := m.out.printed[key]; seen || silentTodo(item) {
		return
	}
	item = sanitizeItem(item)
	level := m.screen.level()
	if level == verbosityLow && groupedItem(item) {
		if m.keepEntry(key, m.renderSettled(item, children, verbosityHigh)) {
			m.live.group = append(m.live.group, item)
		}
		return
	}
	m.flushGroup()
	printed := m.renderSettled(item, children, level)
	full := printed
	if level != verbosityHigh && levelSensitive(item) {
		full = m.renderSettled(item, children, verbosityHigh)
	}
	m.commitFull(key, printed, full)
}

func itemKey(threadID, turnID, itemID string) string {
	return "item:" + threadID + ":" + turnID + ":" + itemID
}

func silentTodo(item rpc.Item) bool {
	return item.Type == "dynamicToolCall" && item.Tool == "todo" && item.Status == "completed"
}

func groupedItem(item rpc.Item) bool {
	return item.Status == "completed" && isToolItem(item)
}

func levelSensitive(item rpc.Item) bool {
	return item.Type != "agentMessage" && item.Type != "userMessage"
}

func (m *model) flushGroup() {
	if len(m.live.group) == 0 {
		return
	}
	summary := groupSummary(m.live.group)
	m.live.group = nil
	m.live.groupN++
	m.commit(fmt.Sprintf("group:%s:%d", m.thread.turnID, m.live.groupN), append(m.gutterRows(summary, m.dimText), ""))
}

func groupSummary(items []rpc.Item) string {
	var commands, files, calls int
	for _, item := range items {
		switch item.Type {
		case "commandExecution":
			commands++
		case "fileChange":
			files += max(1, len(item.Changes))
		default:
			calls++
		}
	}
	var parts []string
	if commands > 0 {
		parts = append(parts, "Ran "+pluralText(commands, "command"))
	}
	if files > 0 {
		parts = append(parts, "edited "+pluralText(files, "file"))
	}
	if calls > 0 {
		parts = append(parts, "called "+pluralText(calls, "tool"))
	}
	return strings.Join(parts, " · ")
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
	view := m.View()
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
	text, ok := m.nextChunk(bound)
	if !ok {
		return nil
	}
	m.out.frozen = m.View()
	m.out.printing = true
	m.anchorState().prints++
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
		if strings.HasPrefix(m.out.pending[0], "\x1b_G") {
			if len(rows) > 0 {
				return rows
			}
			row := m.out.pending[0]
			m.out.pending = m.out.pending[1:]
			return []string{row}
		}
		wrapped := m.screen.wrap(m.out.pending[0], width)
		m.out.pending = m.out.pending[1:]
		room := bound - len(rows)
		if len(wrapped) > room {
			m.out.pending = append(slices.Clone(wrapped[room:]), m.out.pending...)
			wrapped = wrapped[:room]
		}
		rows = append(rows, wrapped...)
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
	return append(m.gutterRows(label+" · "+severity+": "+note, m.dimText), "")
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
	rowStateCells    = 8
	rowLeadWidth     = rowLeadCells + rowStateCells
	rowLabelCells    = 9
	rowMetaCells     = 9
	rowDurationCells = 8
	rowRightCells    = rowMetaCells + rowDurationCells
	evalTool         = "eval"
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
}

func (m *model) renderRow(r row) []string {
	s := &m.screen
	width := terminalWidth(s.width)
	label := m.rowLabel(r.label)
	state := m.rowState(r.state)
	lead := rowLeadCells + s.cells(state) + s.cells(label)
	subjectWidth := max(0, width-lead-rowRightCells)
	line := s.pad(m.rowMark(r.mark), rowLeadCells) + state + label +
		s.pad(s.fit(r.subject, subjectWidth), subjectWidth) +
		s.pad(m.rowMeta(r), rowMetaCells) +
		s.padLeft(s.theme.paint(roleDim, s.fit(r.duration, rowDurationCells)), rowDurationCells)
	out := []string{strings.TrimRight(s.fit(line, width), " ")}
	bodyWidth := max(1, width-lead)
	for _, text := range r.body {
		out = append(out, m.rowBody(text, lead, bodyWidth, r.dimBody)...)
	}
	return append(out, "")
}

func (m *model) rowMark(mark string) string {
	if mark == "" || !m.screen.theme.known {
		return mark
	}
	return m.screen.theme.paintBold(roleText, mark)
}

func (m *model) rowMeta(r row) string {
	s := &m.screen
	if r.hasCounts {
		return m.rowCounts(r.additions, r.deletions)
	}
	shown := s.fit(r.meta, rowMetaCells)
	if r.state == "Failed" && strings.HasPrefix(r.meta, "exit ") && r.meta != "exit 0" {
		return s.theme.paintBold(roleFailedText, shown)
	}
	return s.theme.paint(roleDim, shown)
}

func (m *model) rowCounts(additions, deletions int) string {
	s := &m.screen
	plain := fmt.Sprintf("+%d −%d", additions, deletions)
	if s.cells(plain) > rowMetaCells || !s.theme.known {
		return s.theme.paint(roleDim, s.fit(plain, rowMetaCells))
	}
	return s.theme.paintBold(roleAddedText, fmt.Sprintf("+%d", additions)) + " " +
		s.theme.paint(roleFailedText, fmt.Sprintf("−%d", deletions))
}

func (m *model) renderPrompt(text string) []string {
	s := &m.screen
	bold := sgr(append([]string{"1"}, s.theme.codes(roleText)...))
	lead := s.theme.promptMark(threadHue(m.thread.id)) + " "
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

func (m *model) rowLabel(label string) string {
	if label == "" {
		return ""
	}
	return m.screen.theme.paintBold(roleText, m.screen.fit(label, rowLabelCells)) + " "
}

func (m *model) rowState(word string) string {
	if word == "" {
		return strings.Repeat(" ", rowStateCells)
	}
	shown := m.screen.fit(word, rowStateCells)
	return m.screen.pad(m.stateText(shown), max(rowStateCells, m.screen.cells(shown)+1))
}

func (m *model) stateText(word string) string {
	if word == "Failed" {
		return m.screen.theme.paintBold(roleFailedText, word)
	}
	return m.screen.theme.paint(roleDim, word)
}

func statusWord(status string) string {
	switch status {
	case "completed":
		return "Done"
	case "failed":
		return "Failed"
	case "declined":
		return "Declined"
	case "inProgress":
		return "Working"
	}
	return status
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

var anchorLine = regexp.MustCompile(`^\[.*\S(?:#[0-9A-F]{4}(?:[0-9A-F]{4})?|@r[0-9a-f]{32}\.[0-9a-z]+)\]$`)

func tailoredLines(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), anchorLine.MatchString)
}

func itemBody(item rpc.Item) []string {
	return append(textLines(item.Text), tailoredLines(textLines(item.Output))...)
}

func (m *model) commandRow(item rpc.Item, level string) row {
	r := row{mark: "$", subject: firstLine(item.Command), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, textLines(item.Output), level), dimBody: true}
	if item.ExitCode != nil {
		r.meta = fmt.Sprintf("exit %d", *item.ExitCode)
	}
	return r
}

func changeLabel(kind string) string {
	switch kind {
	case "add":
		return "Created"
	case "delete":
		return "Deleted"
	case "update":
		return "Edited"
	}
	return "Changed"
}

func (m *model) changeRow(change rpc.FileChange, state, level string) row {
	r := row{label: changeLabel(change.Kind), subject: change.Path, state: state}
	if change.DiffOmitted {
		r.body = []string{m.dimText("diff omitted, larger than 1 MiB")}
		return r
	}
	r.additions, r.deletions, r.hasCounts = change.Additions, change.Deletions, true
	r.body = m.adaptiveDiffBody(change, level)
	return r
}

func (m *model) adaptiveDiffBody(change rpc.FileChange, level string) []string {
	if change.ASTSummary == nil {
		return m.diffBody(change.Diff, level)
	}
	summary := *change.ASTSummary
	collapsed := summary.CollapseBody && level != verbosityHigh
	header := m.astHeaderLines(summary, collapsed)
	if collapsed && len(header) > 0 {
		return header
	}
	return append(header, m.diffBody(change.Diff, level)...)
}

func (m *model) diffBody(diff, level string) []string {
	rows := parseDiff(diff)
	width := numberWidth(rows)
	cut := 0
	if level != verbosityHigh && len(rows) > diffPreviewLines {
		cut = len(rows) - diffPreviewLines
		rows = rows[:diffPreviewLines]
	}
	out := make([]string, 0, len(rows)+1)
	for _, r := range rows {
		out = append(out, m.diffRowText(r, width))
	}
	if cut > 0 {
		out = append(out, m.screen.theme.paint(roleDim, fmt.Sprintf("… %d more lines · ctrl+o", cut)))
	}
	return out
}

func (m *model) renderFileChange(item rpc.Item, level string) []string {
	state := statusWord(item.Status)
	if len(item.Changes) == 0 {
		return m.renderRow(row{label: "File change", state: state})
	}
	var out []string
	if len(item.Changes) > 1 {
		out = append(out, rowGutter+fmt.Sprintf("Changed %d files", len(item.Changes)))
	}
	for _, change := range item.Changes {
		diffLevel := level
		if item.Status == "failed" {
			diffLevel = verbosityHigh
		}
		r := m.changeRow(change, state, diffLevel)
		r.body = m.levelBody(item, r.body, level)
		out = append(out, m.renderRow(r)...)
	}
	return out
}

func toolLabel(tool string) string {
	if tool == "" {
		return "Tool"
	}
	return strings.ToUpper(tool[:1]) + tool[1:]
}

func toolSubject(item rpc.Item) string {
	var args struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
		URL     string `json:"url"`
		Prompt  string `json:"prompt"`
		Code    string `json:"code"`
	}
	_ = json.Unmarshal(item.Arguments, &args)
	for _, value := range []string{args.Path, args.Pattern, args.URL, args.Prompt, args.Code} {
		if value != "" {
			return firstLine(sanitizeText(value))
		}
	}
	return ""
}

func (m *model) advisorCard(item rpc.Item) ([]string, bool) {
	var args struct {
		Advisor  string `json:"advisor"`
		Severity string `json:"severity"`
	}
	if !isAdvisorItem(item) || json.Unmarshal(item.Arguments, &args) != nil {
		return nil, false
	}
	return m.renderAdvisorCard(args.Advisor, args.Severity, item.Output), true
}

func (m *model) evalLines(item rpc.Item, level string) []string {
	var args struct {
		Code string `json:"code"`
	}
	decoded := json.Unmarshal(item.Arguments, &args) == nil
	r := row{label: "Eval", state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, itemBody(item), level), dimBody: true}
	switch {
	case !decoded:
	case level == verbosityHigh:
		r.subject = firstLine(sanitizeText(args.Code))
	default:
		r.subject = pluralText(len(textLines(sanitizeText(args.Code))), "line") + " of code"
	}
	if level != verbosityHigh && item.Status != "failed" {
		r.body = nil
	}
	return m.renderRow(r)
}

func (m *model) tailLines(lines []string, keep int) []string {
	extra := len(lines) - keep
	if extra <= 0 {
		return lines
	}
	return append([]string{m.subtleText(fmt.Sprintf("… %d earlier lines", extra))}, lines[extra:]...)
}

func (m *model) levelBody(item rpc.Item, lines []string, level string) []string {
	if item.Status == "failed" || (level != verbosityHigh && item.Type == "commandExecution") {
		return m.tailLines(lines, outputTailLines)
	}
	return lines
}

func (m *model) renderDynamic(item rpc.Item, level string) []string {
	if card, ok := m.advisorCard(item); ok {
		return card
	}
	if silentTodo(item) {
		return nil
	}
	if item.Tool == evalTool {
		return m.evalLines(item, level)
	}
	if item.Tool == subagentTool {
		return m.renderSubagent(item, nil, level)
	}
	return m.renderRow(row{label: toolLabel(item.Tool), subject: toolSubject(item), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, itemBody(item), level), dimBody: true})
}

func (m *model) renderItem(item rpc.Item, level string) []string {
	raw := item.Text
	item = sanitizeItem(item)
	switch item.Type {
	case "userMessage":
		return m.renderPrompt(markKeywords(item.Text, sanitizedSpans(raw, item.Text, spansOf(item.Keywords)), m.screen.theme))
	case "agentMessage":
		if strings.TrimSpace(item.Text) == "" {
			return nil
		}
		if len(item.Text) > markdownFrameBytes {
			return append(strings.Split(item.Text, "\n"), "")
		}
		return append(textLines(m.renderMarkdown(item.Text)), "")
	case "commandExecution":
		return m.renderRow(m.commandRow(item, level))
	case "fileChange":
		return m.renderFileChange(item, level)
	case "dynamicToolCall":
		return m.renderDynamic(item, level)
	default:
		return m.renderOtherItem(item, level)
	}
}

const subagentTool = "task"

func (m *model) attachChild(id string) {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		item := &m.live.items[i]
		if item.Type == "dynamicToolCall" && item.Tool == subagentTool && item.Status == "inProgress" {
			item.children = append(item.children, id)
			return
		}
	}
}

func (m *model) renderSettled(item rpc.Item, children []string, level string) []string {
	if item.Type == "dynamicToolCall" && item.Tool == subagentTool {
		return m.renderSubagent(item, children, level)
	}
	return m.renderItem(item, level)
}

func (m *model) renderSubagent(item rpc.Item, children []string, level string) []string {
	body := make([]string, 0, len(children)+1)
	for _, id := range children {
		body = append(body, "child "+id+" · /resume "+id)
	}
	body = append(body, subagentResult(item)...)
	return m.renderRow(row{label: "Subagent", subject: toolSubject(item), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, body, level), dimBody: true})
}

func subagentResult(item rpc.Item) []string {
	var result struct {
		Data  jsontext.Value `json:"data"`
		Error string         `json:"error"`
	}
	text := cmp.Or(item.Output, item.Text)
	if json.Unmarshal([]byte(text), &result) != nil {
		return itemBody(item)
	}
	if result.Error != "" {
		return []string{"error: " + firstLine(sanitizeText(result.Error))}
	}
	if len(result.Data) == 0 {
		return nil
	}
	return []string{firstLine(sanitizeText(subagentData(result.Data)))}
}

func subagentData(data jsontext.Value) string {
	var text string
	if json.Unmarshal(data, &text) == nil {
		return text
	}
	return string(data)
}

func (m *model) renderOtherItem(item rpc.Item, level string) []string {
	switch item.Type {
	case "reasoning":
		if level == verbosityHigh {
			return m.renderRow(row{label: "Thinking", body: textLines(item.Text), dimBody: true})
		}
		return m.thinkingLine(item.Text)
	case "mcpToolCall":
		return m.renderRow(row{label: "Called", subject: item.Server + "/" + item.Tool, state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, itemBody(item), level), dimBody: true})
	case "contextCompaction":
		return m.renderRow(row{label: "Compacted context", body: textLines(item.Text), dimBody: true})
	}
	return m.renderRow(row{label: item.Type, state: statusWord(item.Status), body: m.levelBody(item, itemBody(item), level), dimBody: true})
}

func (m *model) thinkingLine(text string) []string {
	lines := textLines(text)
	if len(lines) == 0 {
		return nil
	}
	return append(m.gutterRows("Thinking · "+pluralText(len(lines), "line")+" · ctrl+o", m.dimText), "")
}

func terminalWidth(width int) int {
	return max(1, width-1)
}
