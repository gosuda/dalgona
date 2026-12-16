package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const composerMaxRows = 6

type dockPlan struct {
	hairline bool
	live     bool
	band     bool
}

func (p dockPlan) total(rowCount, panelCount int) int {
	n := rowCount + panelCount
	for _, shown := range [...]bool{p.hairline, p.live, p.band} {
		if shown {
			n++
		}
	}
	return n
}

func (m *model) dock() ([]string, int, int) {
	if m.screen.height < 2 {
		return nil, 0, 0
	}
	panel := m.panelLines()
	budget := m.screen.height - 1
	editorLimit := min(composerMaxRows, max(1, m.screen.height-3))
	popupLimit := min(editorLimit, max(1, budget-len(panel)))
	rows, row, col := m.inputRows(m.screen.width, editorLimit, popupLimit)
	plan := planDockBands(len(rows), len(panel), budget)
	if !plan.live {
		rows, row, col = m.shortDockInput(rows, row, col)
	}
	lines := make([]string, 0, plan.total(len(rows), len(panel)))
	if plan.hairline {
		lines = append(lines, m.dockHeaderRow(terminalWidth(m.screen.width)))
		row++
	}
	if h := m.screen.hits; h != nil {
		h.editorY = len(lines)
		h.panelY = len(lines) + len(rows)
		h.panelRows = len(panel)
	}
	lines = append(lines, rows...)
	lines = append(lines, panel...)
	if plan.live {
		lines = append(lines, m.liveRow())
	}
	if plan.band {
		lines = append(lines, m.screen.fit(m.bandRow(), terminalWidth(m.screen.width)))
	}
	return guardCommitLines(lines), row, col
}

func (m *model) shortDockInput(rows []string, row, col int) ([]string, int, int) {
	word, tone := m.liveDiagnostic()
	if word == "" {
		return rows, row, col
	}
	room := terminalWidth(m.screen.width) - promptCells - 2
	if room < 1 {
		return rows, row, col
	}
	prefix := m.screen.truncate(word, room, "") + " "
	cells := m.screen.cells(prefix)
	rows, row, col = m.inputRows(m.screen.width-cells, len(rows), len(rows))
	rows[row] = m.screen.dockTheme().paint(tone, prefix) + rows[row]
	return rows, row, col + cells
}

func planDockBands(rowCount, panelCount, budget int) dockPlan {
	p := dockPlan{hairline: true, live: true, band: true}
	if p.total(rowCount, panelCount) > budget {
		p.hairline = false
	}
	if p.total(rowCount, panelCount) > budget {
		p.band = false
	}
	if p.total(rowCount, panelCount) > budget {
		p.live = false
	}
	return p
}

func (m *model) dockLines() []string {
	lines, _, _ := m.dock()
	return lines
}

func (m *model) dockHeaderRow(width int) string {
	if m.thread.parentID == "" {
		return dockHairline(&m.screen, width)
	}
	return childBackHeaderRow(&m.screen, cmp.Or(m.thread.parentTitle, m.thread.parentID), width)
}

func childBackHeaderRow(s *screenState, parent string, width int) string {
	if width <= 0 {
		return ""
	}
	th := s.dockTheme()
	icons := s.iconSet()
	label := "Back to " + sanitizeText(parent) + icons.separator + "Alt+B"
	lead := strings.Repeat(icons.rule, 2) + " "
	leadCells := s.cells(lead)
	if width <= leadCells+2 {
		return s.fit(th.paint(roleDim, s.fit(label, width)), width)
	}
	shown := s.fit(label, width-leadCells)
	tail := ""
	if rem := width - leadCells - s.cells(shown); rem >= 2 {
		unit := max(1, s.cells(icons.rule))
		tail = " " + th.paintHairline(strings.Repeat(icons.rule, (rem-1)/unit))
	}
	return s.fit(th.paintHairline(lead)+th.paint(roleDim, shown)+tail, width)
}

func (m *model) panelOpen() bool {
	return m.machines != nil || m.hasDecision() || m.list != nil || m.settings != nil || m.login != nil || m.help != nil || m.info != nil
}

func (m *model) inputRows(width, limit, popupLimit int) ([]string, int, int) {
	if m.machines != nil {
		text, cursor := m.machineInput(width)
		return []string{text}, 0, cursor
	}
	if m.popupShown() {
		return m.editorRows(width, popupLimit)
	}
	if !m.panelOpen() {
		return m.editorRows(width, limit)
	}
	line, col := m.panelInputLine(width)
	return []string{line}, 0, col
}

func (m *model) pickerOpen() bool {
	return len(m.approvals) == 0 && m.confirm == nil && m.list != nil
}

func (m *model) textMode() inputMode {
	if m.panelCommandFocused() {
		return inputPrompt
	}
	if m.typingAnswer() {
		return inputAnswer
	}
	if m.approvalSteerable() {
		return inputPrompt
	}
	if m.pickerOpen() {
		if m.list.pending != "" {
			return inputTarget
		}
		return inputFilter
	}
	if m.loginTyping() {
		return inputAPIKey
	}
	if m.infoTyping() {
		return inputInfo
	}
	return m.input.mode
}

func (m *model) hasStaticOverlay() bool {
	return m.review != nil || m.confirm != nil || m.help != nil || m.settings != nil
}

func (m *model) composerInputBlocked() bool {
	if m.hasStaticOverlay() || (m.info != nil && !m.infoTyping()) {
		return true
	}
	if len(m.approvals) > 0 && (m.approvals[0].card != nil || !m.canSteerApproval()) {
		return true
	}
	return m.login != nil && !m.loginTyping()
}

func (m *model) promptGlyph() string {
	if m.textMode() == inputShell {
		if m.input.shellExcluded {
			return "!!"
		}
		return m.iconSet().inputLabel(inputShell)
	}
	return m.iconSet().inputLabel(inputPrompt)
}

func (m *model) panelInputLine(width int) (string, int) {
	if card := m.activeAsk(); card != nil && !m.panelCommandFocused() {
		if card.ask.edit != "" && !m.approvals[0].steer {
			return m.askFieldLine(card, width)
		}
		return m.draftLine(width)
	}
	switch mode := m.textMode(); mode {
	case inputPrompt, inputShell:
		return m.draftLine(width)
	case inputFilter, inputTarget, inputAnswer, inputAPIKey, inputInfo:
		return m.fieldLine(mode, width)
	}
	return m.draftLine(width)
}

func (m *model) draftLine(width int) (string, int) {
	first := m.screen.expand(m.input.composer.firstLine())
	prompt := m.screen.dockTheme().hueText(threadHue(m.thread.id), m.promptGlyph())
	line := m.screen.fit(prompt+first, terminalWidth(width))
	return line, min(promptCells+m.screen.cells(first), terminalWidth(width))
}

func (m *model) fieldLine(mode inputMode, width int) (string, int) {
	label := m.fieldLabel(mode)
	text := m.input.field.text
	if mode == inputAPIKey {
		text = []rune(strings.Repeat("*", len(text)))
	}
	room := terminalWidth(width) - m.screen.cells(label)
	window, caret := fieldWindow(&m.screen, text, m.input.field.cursor, room)
	return m.screen.fit(label+window, terminalWidth(width)), m.screen.cells(label) + caret
}

func (m *model) fieldLabel(mode inputMode) string {
	if mode == inputTarget {
		return reviewLabel(m.list.pending) + ": "
	}
	if mode == inputAPIKey && m.login != nil && m.login.phase == loginWaiting {
		return "Code or URL: "
	}
	if mode == inputInfo && m.info != nil && m.info.inputLabel != "" {
		return m.info.inputLabel
	}
	return m.iconSet().inputLabel(mode)
}

type fieldClusters struct {
	source string
	stops  []int
}

func fieldWindow(s *screenState, text []rune, cursor, room int) (string, int) {
	field := fieldClusters{source: string(text)}
	at := len(string(text[:cursor]))
	if s.cells(displayText(field.source)) <= room {
		return s.expandDisplay(field.source), s.cells(displayText(field.source[:at]))
	}
	field.stops = textinput.Boundaries(field.source)
	caret, _ := slices.BinarySearch(field.stops, at)
	left, right := field.grow(s, caret, room)
	prefix := ""
	if left > 0 {
		prefix = "..."
	}
	return s.expand(field.window(left, right)), s.cells(prefix + displayText(field.source[field.stops[left]:field.stops[caret]]))
}

func (f fieldClusters) grow(s *screenState, caret, room int) (int, int) {
	left, right := caret, caret
	for grown := true; grown; {
		grown = false
		if right < len(f.stops)-1 && s.cells(f.window(left, right+1)) <= room {
			right++
			grown = true
		}
		if left > 0 && s.cells(f.window(left-1, right)) <= room {
			left--
			grown = true
		}
	}
	return left, right
}

func (f fieldClusters) window(left, right int) string {
	var window strings.Builder
	if left > 0 {
		window.WriteString("...")
	}
	window.WriteString(displayText(f.source[f.stops[left]:f.stops[right]]))
	if right < len(f.stops)-1 {
		window.WriteString("...")
	}
	return window.String()
}

func (m *model) editorRows(width, limit int) ([]string, int, int) {
	lines, row, col := m.input.composer.layout(&m.screen, width, m.draftSpans(), m.screen.dockTheme())
	start := max(0, row-limit+1)
	end := min(len(lines), start+limit)
	if h := m.screen.hits; h != nil {
		h.editorStart = start
		h.editorRows = end - start
		h.editorWidth = width
		h.editorCaret = row
	}
	prompt := m.screen.dockTheme().hueText(threadHue(m.thread.id), m.promptGlyph())
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lead := strings.Repeat(" ", promptCells)
		if i == 0 {
			lead = prompt
		}
		rows = append(rows, m.screen.fit(lead+lines[i], terminalWidth(width)))
	}
	return rows, row - start, col + promptCells
}

const (
	liveTagCells   = 10
	liveStateCells = 8
	elapsedCells   = 7
	liveCallsCells = 7
	livePlanCells  = 12
	liveQueueCells = 10
	liveTextCells  = 22
)

type liveField struct {
	text  string
	cells int
}

func stateWord(state, lastTurnStatus string) string {
	switch state {
	case stateUnknown:
		return "Unknown"
	case stateRunning:
		return uilanguage.Working.Label().Word
	case stateAwaitingApproval, stateAwaitingInput:
		return uilanguage.Waiting.Label().Word
	case stateInterrupted:
		return uilanguage.Stopped.Label().Word
	case stateFailed:
		return uilanguage.Failed.Label().Word
	case stateDisconnected:
		return uilanguage.Offline.Label().Word
	case stateIdle:
		if lastTurnStatus == stateIdle {
			return uilanguage.Done.Label().Word
		}
		return uilanguage.Ready.Label().Word
	}
	return ""
}

func (m *model) liveRow() string {
	width := terminalWidth(m.screen.width)
	if status := m.askLiveStatus(); status != "" {
		return m.screen.fit(m.screen.dockTheme().paint(roleDim, status), width)
	}
	hinted := m.hint.text != ""
	fields := m.rowFields(width, hinted)
	gap := m.liveGap(fields, width, hinted)
	var row strings.Builder
	for index, field := range fields {
		if index > 1 {
			row.WriteByte(' ')
		}
		row.WriteString(field.text)
	}
	row.WriteString(strings.Repeat(" ", gap))
	row.WriteString(m.screen.cutText(m.liveText(), max(0, width-fieldsWidth(fields)-gap)))
	return m.screen.truncate(row.String(), width, "")
}

func (m *model) rowFields(width int, hinted bool) []liveField {
	if hinted {
		head := m.liveHead(width)
		if width-fieldsWidth(head) < liveTextCells {
			if m.candyState() != candyIntact {
				return head[:1]
			}
			return nil
		}
		return head
	}
	fields := m.liveFields(width)
	if !m.liveCovers() {
		return fields
	}
	for len(fields) > 2 && width-fieldsWidth(fields) < liveTextCells {
		fields = trimBlankFields(fields[:len(fields)-1], width)
	}
	return fields
}

func (m *model) liveCovers() bool {
	if m.notice != "" || m.settings != nil && m.settings.saveErr != "" {
		return true
	}
	if len(m.approvals) > 0 || m.thread.state == stateAwaitingApproval || m.thread.state == stateAwaitingInput {
		return true
	}
	_, waiting := m.retryRemaining()
	return waiting
}

func (m *model) liveGap(fields []liveField, width int, hinted bool) int {
	if len(fields) == 0 || strings.HasSuffix(ansi.Strip(fields[len(fields)-1].text), " ") {
		return 0
	}
	need := len("...")
	if hinted {
		need = m.screen.cells(m.hint.text)
	}
	if width-fieldsWidth(fields)-1 >= need {
		return 1
	}
	return 0
}

func (m *model) liveDiagnostic() (string, role) {
	switch m.candyState() {
	case candyHairlineCrack:
		if m.highContext() {
			return "High context" + m.iconSet().separator + "85%+", roleWarningText
		}
		return fmt.Sprintf("Stuck%s%d fails", m.iconSet().separator, m.thread.candyFails), roleWarningText
	case candyStampedClean:
		return "Verified", roleDim
	case candyIntact:
		return "", roleDim
	}
	return "", roleDim
}

func (m *model) liveHead(width int) []liveField {
	tag := liveField{text: m.liveTag(), cells: liveTagCells}
	if word, tone := m.liveDiagnostic(); word != "" {
		tag = m.diagnosticTag(tag, m.screen.dockTheme().paint(tone, word), width)
	}
	return []liveField{tag, {text: m.liveElapsed(), cells: elapsedCells}}
}

func (m *model) diagnosticTag(tag liveField, word string, width int) liveField {
	prefix := "  "
	start := 2
	cells := m.screen.cells(word)
	if m.thread.state != stateIdle && width >= liveTagCells+1+cells {
		prefix = tag.text + " "
		start = liveTagCells + 1
	} else if width < start+cells {
		prefix = ""
		start = 0
	}
	field := max(20, cells+1)
	text := m.screen.pad(word, field)
	return liveField{text: prefix + text, cells: start + field}
}

func (m *model) liveFields(width int) []liveField {
	fields := append(m.liveHead(width),
		liveField{text: m.liveCalls(), cells: liveCallsCells},
		liveField{text: m.livePlan(), cells: livePlanCells},
		liveField{text: m.liveQueued(), cells: liveQueueCells},
	)
	for _, index := range []int{4, 3, 2} {
		if fieldsWidth(fields) <= width {
			break
		}
		fields = slices.Delete(fields, index, index+1)
	}
	return trimBlankFields(fields, width)
}

func trimBlankFields(fields []liveField, width int) []liveField {
	if width-fieldsWidth(fields) >= liveTextCells {
		return fields
	}
	for len(fields) > 0 && strings.TrimSpace(fields[len(fields)-1].text) == "" {
		fields = fields[:len(fields)-1]
	}
	return fields
}

func fieldsWidth(fields []liveField) int {
	total := max(len(fields)-2, 0)
	for _, field := range fields {
		total += field.cells
	}
	return total
}

func (m *model) liveFreeWidth() int {
	width := terminalWidth(m.screen.width)
	fields := m.rowFields(width, false)
	return width - fieldsWidth(fields) - m.liveGap(fields, width, false)
}

func (s *screenState) cutText(text string, n int) string {
	if n < 3 && s.cells(text) > n {
		return strings.Repeat(".", n)
	}
	return s.fit(text, n)
}

func (s *screenState) pad(text string, n int) string {
	return text + strings.Repeat(" ", max(0, n-s.cells(text)))
}

func (s *screenState) padLeft(text string, n int) string {
	return strings.Repeat(" ", max(0, n-s.cells(text))) + text
}

func (m *model) displayStateWord() string {
	if m.thread.state == stateIdle && m.thread.id == "" {
		if word := m.startupWord(); word != "" {
			return word
		}
	}
	return stateWord(m.thread.state, m.thread.lastTurnStatus)
}

func (m *model) liveTag() string {
	word := m.displayStateWord()
	if word == "" {
		return strings.Repeat(" ", liveTagCells)
	}
	th := m.screen.dockTheme()
	padded := m.screen.pad(m.screen.fit(word, liveStateCells), liveStateCells)
	if m.thread.state == stateRunning && len(m.approvals) == 0 {
		return th.liveTag(threadHue(m.thread.id), m.screen.spin.View()+" "+padded)
	}
	prefix := m.screen.pad(m.iconSet().statusMark(word), 2)
	switch m.thread.state {
	case stateFailed:
		return prefix + th.paintBold(roleFailedText, padded)
	case stateDisconnected:
		return prefix + th.paint(roleWarningText, padded)
	default:
		return prefix + th.paint(roleDim, padded)
	}
}

func (m *model) liveElapsed() string {
	if !m.turnLive() || m.thread.turnStartedAt.IsZero() {
		return strings.Repeat(" ", elapsedCells)
	}
	text := formatElapsed(m.now().Sub(m.thread.turnStartedAt))
	return m.screen.padLeft(m.screen.dockTheme().paint(roleDim, text), elapsedCells)
}

func (m *model) liveCalls() string {
	count := 0
	for _, item := range m.live.items {
		if isToolItem(item.Item) {
			count++
		}
	}
	if count == 0 {
		return strings.Repeat(" ", liveCallsCells)
	}
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, countText(count, "run")), liveCallsCells)
}

func (m *model) livePlan() string {
	if len(m.live.plan) == 0 {
		return strings.Repeat(" ", livePlanCells)
	}
	done := 0
	for _, step := range m.live.plan {
		if step.Status == "completed" {
			done++
		}
	}
	text := numberText(done) + "/" + numberText(len(m.live.plan)) + " plan"
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, text), livePlanCells)
}

func (m *model) liveQueued() string {
	if len(m.queue) == 0 {
		return strings.Repeat(" ", liveQueueCells)
	}
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, countText(len(m.queue), "queued")), liveQueueCells)
}

func countText(n int, word string) string {
	return numberText(n) + " " + word
}

func numberText(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

func isToolItem(item rpc.Item) bool {
	switch item.Type {
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall":
		return !isAdvisorItem(item)
	}
	return false
}

type liveCoverKind int

const (
	coverNone liveCoverKind = iota
	coverHint
	coverSettingsError
	coverRetryWait
)

func (m *model) liveCover() (liveCoverKind, time.Duration) {
	switch {
	case m.hint.text != "":
		return coverHint, 0
	case m.settings != nil && m.settings.saveErr != "":
		return coverSettingsError, 0
	}
	if left, ok := m.retryRemaining(); ok {
		return coverRetryWait, left
	}
	return coverNone, 0
}

func (m *model) noticeShown() bool {
	kind, _ := m.liveCover()
	return kind == coverNone
}

func (m *model) liveText() string {
	switch kind, left := m.liveCover(); kind {
	case coverHint:
		return m.screen.dockTheme().paint(roleDim, m.hint.text)
	case coverSettingsError:
		return m.screen.dockTheme().paintBold(roleFailedText, m.settings.saveErr)
	case coverRetryWait:
		return m.iconSet().hint(retryLine(left))
	case coverNone:
	}
	if m.notice != "" {
		notice := m.visibleNotice()
		if m.noticeError {
			return m.screen.dockTheme().paintBold(roleFailedText, notice)
		}
		return notice
	}
	return m.activity()
}

func (m *model) visibleNotice() string {
	notice := m.noticeLine()
	if m.noticeAction != "" && m.noticePrinted && m.screen.cells(notice) > m.liveFreeWidth() {
		return m.noticeAction
	}
	return notice
}

func (m *model) noticeLine() string {
	return strings.ReplaceAll(m.notice, "\n", m.iconSet().separator)
}

func (m *model) decisionActivity() string {
	card := m.approvals[0].card
	var reason, standalone string
	switch {
	case card == nil:
		reason, standalone = uilanguage.NeedsApproval, "Waiting for your approval"
	case card.askWaiting(m.now()):
		reason, standalone = "for the host", askWaitStatus
	case card.sent:
		reason, standalone = "for the server", "Waiting for the server"
	default:
		reason, standalone = uilanguage.NeedsAnswer, "Waiting for your answer"
	}
	if m.thread.state == stateAwaitingApproval || m.thread.state == stateAwaitingInput {
		return reason
	}
	return standalone
}

func (m *model) activity() string {
	if queued := m.queuedAsks(); queued != "" {
		return queued
	}
	if len(m.approvals) > 0 {
		return m.decisionActivity()
	}
	switch m.thread.state {
	case stateAwaitingApproval:
		return uilanguage.NeedsApproval
	case stateAwaitingInput:
		return uilanguage.NeedsAnswer
	}
	if left, ok := m.retryRemaining(); ok {
		return m.iconSet().hint(retryLine(left))
	}
	return cmp.Or(m.toolActivity(), m.currentPlanStepText(), m.streamActivity())
}

func (m *model) toolActivity() string {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if !isToolItem(m.live.items[i].Item) {
			continue
		}
		if text := m.live.items[i].activity(m.iconSet().separator); text != "" {
			return text
		}
	}
	return ""
}

func (m *model) currentPlanStepText() string {
	for _, status := range [...]string{"inProgress", "pending"} {
		for _, step := range m.live.plan {
			if step.Status == status {
				return firstLine(sanitizeText(step.Step))
			}
		}
	}
	return ""
}

func (m *model) streamActivity() string {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if !isAdvisorItem(m.live.items[i].Item) {
			return m.live.items[i].activity(m.iconSet().separator)
		}
	}
	return ""
}

func activityLabel(item rpc.Item) string {
	switch item.Type {
	case "reasoning":
		return "Thinking"
	case "agentMessage":
		return "Writing"
	case "commandExecution":
		return "Running " + firstLine(sanitizeText(item.Command))
	case "fileChange":
		if len(item.Changes) == 0 {
			return "Editing files"
		}
		return "Editing " + item.Changes[0].Path
	case "mcpToolCall":
		return "Calling " + item.Server + "/" + item.Tool
	case "dynamicToolCall":
		if item.Tool == "task" {
			return "Subagent"
		}
		return item.Tool
	}
	return ""
}

func (m *model) decisionLines() []string {
	if m.approvals[0].card != nil {
		return m.questionLines(panelRowWidth(&m.screen), panelRows(panelAsk, m.screen.height))
	}
	return framePanel(&m.screen, m.approvalPanel(), panelRows(panelApproval, m.screen.height))
}

func (m *model) panelLines() []string {
	switch {
	case m.machines != nil:
		panel := m.machines.view(&m.screen)
		return framePanel(&m.screen, panel, panelRows(panel.layout, m.screen.height))
	case len(m.approvals) > 0:
		return m.decisionLines()
	case m.confirm != nil:
		return framePanel(&m.screen, m.confirmPanel(), panelRows(panelConfirm, m.screen.height))
	case m.list != nil:
		return framePanel(&m.screen, m.listPanelView(), panelRows(panelList, m.screen.height))
	default:
		return m.panelOverlayLines()
	}
}

func (m *model) panelOverlayLines() []string {
	switch {
	case m.popupShown():
		return m.popupLines()
	case m.settings != nil:
		return framePanel(&m.screen, m.settingsView(), panelRows(panelSettings, m.screen.height))
	case m.login != nil:
		return framePanel(&m.screen, m.loginPanelView(), panelRows(panelLogin, m.screen.height))
	case m.help != nil:
		return framePanel(&m.screen, m.helpView(), panelRows(panelHelp, m.screen.height))
	case m.info != nil:
		return framePanel(&m.screen, m.infoView(), panelRows(panelHelp, m.screen.height))
	default:
		return nil
	}
}

func (m model) dockView() tea.View {
	lines, row, col := m.dock()
	view := tea.NewView(strings.Join(lines, "\n"))
	view.ReportFocus = true
	view.Cursor = tea.NewCursor(min(col, max(0, m.screen.width-1)), row)
	view.Cursor.Blink = m.screen.motion
	return view
}
