package tui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func (m model) Init() tea.Cmd {
	return tea.Batch(m.input.composer.Focus(), tea.RequestBackgroundColor, tea.RequestTerminalVersion)
}

func (m *model) handleMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	case notificationMsg, serverRequestMsg, resultMsg, debounceMsg, searchResultMsg, shellResultMsg, imageMsg:
		return m.updateAsync(msg)
	case spinner.TickMsg:
		return m.updateTick(msg)
	case keywordTickMsg:
		return m.sendKeywordMatch(msg)
	case uiStallCheckMsg:
		m.handleStallCheck(msg)
		return nil
	case machineRefresh, hintExpiredMsg, renderedMsg, reviewImageMsg, approvalArmedMsg, subagentDockTickMsg, topologyDiagramMsg, externalEditorMsg:
		return m.handlePassiveMsg(msg)
	default:
		return m.handleTerminalMsg(msg)
	}
}

func (m *model) handlePassiveMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case machineRefresh:
		return m.requestKittyFont()
	case hintExpiredMsg:
		m.expireHint(msg)
		return nil
	case renderedMsg:
		m.applyRendered(msg)
		return nil
	case reviewImageMsg:
		return m.emitReviewImage(msg)
	case subagentDockTickMsg:
		m.handleSubagentTick(msg)
		return nil
	case topologyDiagramMsg:
		m.applyTopologyDiagram(msg)
		return nil
	case externalEditorMsg:
		m.applyExternalEditor(msg)
		return nil
	default:
		return nil
	}
}

func (m *model) handleTerminalMsg(msg tea.Msg) tea.Cmd {
	if command, handled := m.updateTerminal(msg); handled {
		return command
	}
	return m.updateComposer(msg)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, command := m.update(msg)
	return next, command
}

func (m model) update(msg tea.Msg) (model, tea.Cmd) {
	entered := m.now()
	m.anchorState().revision++
	command := m.reduce(msg)
	tick := m.scheduleTick()
	settle := m.settle()
	printCommand := m.drain()
	arm := m.scheduleApprovalArm()
	anchor := m.anchorDock()
	quit := m.finishQuit()
	suspend := m.finishSuspend()
	renders := m.takeRenderCommands()
	reviewImage := m.takeReviewImage()
	watchdog := m.watchOutputProgress()
	m.recordUpdateTiming(entered)
	return m, tea.Batch(command, tick, arm, settle, printCommand, anchor, quit, suspend, renders, reviewImage, watchdog)
}

func (m *model) reduce(msg tea.Msg) tea.Cmd {
	before := m.input.draft().Value()
	notice := m.notice
	command := m.handleMsg(msg)
	if m.startupLoginPending() {
		command = tea.Batch(command, m.offerStartupLogin())
	}
	m.syncHistory()
	command = tea.Batch(command, m.syncResumeSearch(), m.syncSettings())
	if m.input.panelDraft == nil && m.input.composer.Value() != before {
		m.saveWorkspaceDraft()
		command = tea.Batch(command, m.matchKeywords())
	}
	if m.notice != notice {
		m.noticePrinted = false
	}
	if !m.noticePrinted {
		m.commitOverflowNotice()
	}
	return command
}

func (m *model) updateTerminal(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resizeTerminal(msg)
	case tea.CursorPositionMsg:
		return m.answerDock(msg), true
	case dockLandedMsg:
		return m.caretLanded(msg), true
	case dockQueryTimeoutMsg, dockMoveTimeoutMsg, dockHoldMsg, dockWrittenMsg:
		m.updateDockEvent(msg)
	case tea.FocusMsg, tea.BlurMsg:
		m.applyFocus(msg)
	case tea.MouseWheelMsg, tea.MouseClickMsg:
		return m.mouseEvent(msg), true
	case tea.ModeReportMsg:
		m.applyModeReport(msg)
	default:
		return m.updateTerminalTail(msg)
	}
	return nil, true
}

func (m *model) resizeTerminal(msg tea.WindowSizeMsg) {
	if msg.Width != m.screen.width || msg.Height != m.screen.height {
		m.out.welcomeMark = nil
	}
	m.accountForDockReflow(msg)
	m.screen.width = max(msg.Width, 0)
	m.screen.height = max(msg.Height, 0)
	m.input.composer.SetWidth(m.screen.width)
	m.fitReview()
	m.review.markItermDirty()
	m.refreshAgentsPanel()
	if p := m.settings; p != nil && p.saveErr != "" && !p.saveErrPrinted {
		p.saveErrPrinted = m.commitOverflow(p.saveErr, p.saveErr, true)
	}
	if !m.noticePrinted {
		m.commitOverflowNotice()
	}
	if m.out.printing {
		m.out.frozen = m.withFrameMeta(m.liveFrame())
	}
}

func (m *model) updateDockEvent(msg tea.Msg) {
	switch msg := msg.(type) {
	case dockQueryTimeoutMsg:
		m.queryExpired(msg)
	case dockMoveTimeoutMsg:
		m.moveExpired(msg)
	case dockHoldMsg:
		m.holdExpired(msg)
	case dockWrittenMsg:
		m.anchorState().written(msg)
	}
}

func (m *model) applyFocus(msg tea.Msg) {
	_, blurred := msg.(tea.BlurMsg)
	m.screen.focused = !blurred
	m.input.composer.focused = !blurred
}

func (m *model) updateTerminalTail(msg tea.Msg) (tea.Cmd, bool) {
	if m.updateFrame(msg) {
		return nil, true
	}
	return m.updateColour(msg)
}

func (m *model) updateFrame(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.TerminalVersionMsg:
		m.anchorState().tmux = strings.HasPrefix(msg.Name, "tmux ")
	case printedMsg:
		m.anchorState().restoreRow = 0
		m.out.printing = false
		m.out.started = true
		m.watchdog.clearPrint()
	case settledMsg:
		if msg.n == m.out.settleN {
			m.out.settling = false
			m.watchdog.clearSettle()
		}
	case tea.ResumeMsg:
		m.leaving = false
		m.out.welcomeMark = nil
	default:
		return false
	}
	return true
}

func (m *model) updateAsync(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case debounceMsg:
		return m.applyDebounce(msg)
	case searchResultMsg:
		m.applySearch(msg)
		return nil
	case notificationMsg:
		return m.applyNotification(msg)
	case serverRequestMsg:
		return m.applyRequest(msg)
	case resultMsg:
		return m.applyResultMessage(msg)
	case shellResultMsg:
		m.applyShell(msg)
	case imageMsg:
		m.applyImage(msg)
	}
	return nil
}

func (m *model) applyResultMessage(msg resultMsg) tea.Cmd {
	switch msg.op {
	case "resumeSearch":
		m.applyResumeSearch(msg)
		return nil
	case "keywordMatch":
		m.applyKeywordMatch(msg)
		return nil
	case "send", "steer":
		if draft := m.input.panelDraft; draft != nil && msg.err != nil {
			defer m.resumePanelCommand(m.input.composer, draft)
			m.input.composer, m.input.panelDraft = draft.editor, nil
		}
	}
	command := m.applyResult(msg)
	if msg.err != nil && m.approvalSteerable() && m.composerHasDraft() {
		m.approvals[0].steer = true
	}
	return command
}

func (m *model) decisionKey(msg tea.KeyPressMsg) tea.Cmd {
	if len(m.approvals) == 0 {
		return m.confirmKey(msg.String())
	}
	if m.approvals[0].card != nil {
		return m.answerQuestionKey(msg)
	}
	return m.answerApprovalKey(msg)
}

func (m *model) decisionExit(key string) bool {
	const command = "/exit"
	prefix := m.input.exitPrefix
	m.input.exitPrefix = ""
	if !m.hasDecision() {
		return false
	}
	if len(m.approvals) > 0 {
		if quit, handled := m.fieldExit(key); handled {
			return quit
		}
	}
	if key == "enter" {
		return prefix == command
	}
	if strings.HasPrefix(command[len(prefix):], key) {
		m.input.exitPrefix = command[:len(prefix)+len(key)]
	}
	return false
}

func (m *model) fieldExit(key string) (quit, handled bool) {
	open := &m.approvals[0]
	switch {
	case open.steer:
		return false, true
	case open.card != nil && open.card.typing:
		return key == "enter" && m.input.field.value() == "/exit", true
	case m.editingAsk():
		return key == "enter" && *open.card.askField() == "/exit", true
	default:
		return false, false
	}
}

func (m *model) overlayKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	key := msg.String()
	switch {
	case m.review != nil:
		if key == "/" {
			m.closeReview()
			return m.panelCommand(msg), true
		}
		m.reviewKey(msg)
		return nil, true
	case key == "ctrl+o":
		m.input.exitPrefix = ""
		return m.openReviewShortcut(), true
	case m.panelCommandFocused():
		return m.panelCommandKey(msg), true
	case m.decisionExit(key):
		m.quit()
		return nil, true
	case m.hasDecision():
		return m.decisionKey(msg), true
	case m.panelStartsCommand(key):
		return m.panelCommand(msg), true
	default:
		return m.panelOverlayKey(msg, key)
	}
}

func (m *model) panelCommandKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if !m.panelOpen() {
		if command, handled := m.popupKey(msg); handled {
			return command
		}
		return m.commandLineKey(msg, key)
	}
	if !m.hasDecision() && m.panelStartsCommand(key) {
		return m.panelCommand(msg)
	}
	if key != "enter" && key != "alt+enter" {
		return m.updateComposer(msg)
	}
	if len(m.input.composer.chips) == 0 && m.input.composer.Value() == "/exit" {
		m.input.composer.SetValue("")
		m.quit()
	}
	return nil
}

func (m *model) commandLineKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	if m.input.mode != inputShell {
		return m.promptKey(msg, key)
	}
	if key == "enter" || key == "alt+enter" {
		_, command, _ := m.slashSubmit(m.input.composer, "")
		return command
	}
	return m.updateComposer(msg)
}

func (m *model) panelFieldExit() bool {
	switch {
	case m.settings != nil:
		return m.focusedRow().key == sandboxRootsKey && m.settings.roots.value() == "/exit"
	case m.login != nil && m.login.phase == loginProviders:
		return m.login.filter == "/exit"
	case m.list != nil, m.loginTyping(), m.infoTyping():
		return m.input.field.value() == "/exit"
	}
	return false
}

func (m *model) panelStartsCommand(key string) bool {
	if key != "/" {
		return false
	}
	switch {
	case m.list != nil:
		return m.list.kind == queueKind || (m.list.pending == "" && m.list.kind != historyKind && m.input.field.value() == "")
	case m.settings != nil:
		return m.focusedRow().key != sandboxRootsKey
	case m.login != nil:
		return m.login.phase == loginMethods
	case m.info != nil:
		return !m.infoTyping()
	}
	return m.help != nil
}

func (m *model) resumePanelCommand(command editor, draft *suspendedDraft) {
	m.saveWorkspaceDraft()
	draft.editor = m.input.composer
	m.input.composer, m.input.panelDraft = command, draft
}

func (m *model) panelCommandFocused() bool {
	origin := m.input.panelDraft
	return origin != nil && m.review == nil && (m.list == nil || m.list == origin.list || m.hasDecision())
}

func (m *model) panelCommand(msg tea.KeyPressMsg) tea.Cmd {
	if !m.hasDecision() && m.panelStartsCommand(msg.String()) {
		switch {
		case m.list != nil:
			m.closeList()
		case m.settings != nil:
			m.closeSettings()
		case m.login != nil:
			m.closeLogin()
		case m.info != nil:
			m.closeInfo()
		default:
			m.help = nil
		}
	}
	if m.input.panelDraft == nil {
		m.input.panelDraft = &suspendedDraft{editor: m.input.composer}
		m.matchSeq++
	}
	m.input.panelDraft.list = m.list
	m.input.composer.SetValue("")
	return m.updateComposer(msg)
}

func (m *model) openReviewShortcut() tea.Cmd {
	if m.info != nil && m.info.kind == infoAgents {
		return m.openTopologyReview()
	}
	m.openReview()
	return nil
}

func (m *model) panelOverlayKey(msg tea.KeyPressMsg, key string) (tea.Cmd, bool) {
	if key == "enter" && m.panelFieldExit() {
		m.quit()
		return nil, true
	}
	switch {
	case m.list != nil:
		return m.listKey(msg), true
	case m.settings != nil:
		return m.settingsKey(msg), true
	case m.login != nil:
		return m.loginKey(msg), true
	case m.help != nil:
		m.helpKey(key)
		return nil, true
	case m.info != nil:
		return m.infoKey(msg), true
	}
	return nil, false
}

func (m *model) composerKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	switch key {
	case "up":
		if m.recallOlder() {
			return nil
		}
	case "down":
		if m.recallNewer() {
			return nil
		}
	}
	return m.updateComposer(msg)
}

func (m *model) keyCommand(msg tea.KeyPressMsg) tea.Cmd {
	if msg.String() == "alt+esc" {
		esc := tea.KeyPressMsg{Code: tea.KeyEscape}
		return tea.Batch(m.keyCommand(esc), m.keyCommand(esc))
	}
	m.noticef("")
	key := msg.String()
	if command, handled := m.guardKey(key); handled {
		return command
	}
	if command, handled := m.overlayKey(msg); handled {
		return command
	}
	if m.followupKey(msg) {
		return nil
	}
	if command, handled := m.shellKey(key, msg); handled {
		return command
	}
	if command, handled := m.popupKey(msg); handled {
		return command
	}
	return m.promptKey(msg, key)
}

func (m *model) promptKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	if cmd, handled := m.promptShortcutKey(key); handled {
		return cmd
	}
	switch key {
	case "enter":
		return m.enterPrompt()
	case "alt+enter":
		return m.queueFollowup()
	case "?":
		return m.questionKey(msg, key)
	case "esc":
		return m.escape()
	default:
		return m.composerKey(msg, key)
	}
}

func (m *model) promptShortcutKey(key string) (tea.Cmd, bool) {
	switch key {
	case "ctrl+v":
		return m.clipboardImage(), true
	case "ctrl+r":
		m.openHistorySearch()
		return nil, true
	case "ctrl+g":
		return m.openExternalEditor(), true
	case "shift+tab":
		return m.cyclePromptMode(), true
	case "alt+b":
		if m.thread.parentID == "" {
			return nil, false
		}
		return m.backToParent(), true
	default:
		return nil, false
	}
}

func (m *model) updateKey(msg tea.KeyPressMsg) tea.Cmd {
	m.mousePending = mouseChoice{}
	if msg.String() == "f6" {
		m.mouseEnabled = !m.mouseEnabled
		return nil
	}
	abandon := msg.String() == "esc" && m.panelCommandFocused()
	var command tea.Cmd
	if !abandon {
		command = m.keyCommand(msg)
	}
	if draft := m.input.panelDraft; draft != nil && (abandon || m.input.composer.empty()) {
		draft.width = m.input.composer.width
		m.input.composer = draft.editor
		m.input.panelDraft = nil
		m.input.popup = nil
	}
	return tea.Batch(command, m.syncPopup(false))
}

func (m *model) followupKey(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "alt+q":
		m.openQueue()
		return true
	case "alt+up":
		if m.input.composer.empty() && len(m.queue) > 0 {
			m.dequeueFollowup()
			return true
		}
	}
	return false
}

func (m *model) guardKey(key string) (tea.Cmd, bool) {
	switch key {
	case "ctrl+c":
		return m.exitKey(), true
	case "ctrl+z":
		m.suspend()
		return nil, true
	}
	if key != "esc" {
		m.clearGuard()
	}
	return nil, false
}

func (m *model) exitKey() tea.Cmd {
	m.closeReview()
	if m.hint.pending == "exit" {
		m.quit()
		return nil
	}
	if m.input.panelDraft != nil {
		m.input.composer.SetValue("")
		return m.setHint("Ctrl+C again to exit", "exit")
	}
	draft := m.input.composer.Expanded()
	if textinput.Blank(draft) {
		return m.setHint("Ctrl+C again to exit", "exit")
	}
	m.input.history.saveDraft(m.input.composer, draft)
	m.input.history.rewind()
	hint := "Draft saved to history · Ctrl+C again to exit"
	if len(m.input.composer.images()) > 0 {
		hint = "Draft saved to history, images dropped · Ctrl+C again to exit"
	}
	m.input.composer.SetValue("")
	m.clearWorkspaceDraft()
	return m.setHint(m.iconSet().hint(hint), "exit")
}

func (m *model) recallOlder() bool {
	if !m.input.composer.onFirstRow(&m.screen) {
		return false
	}
	return m.input.history.older(&m.input.composer)
}

func (m *model) recallNewer() bool {
	if !m.input.composer.onLastRow(&m.screen) {
		return false
	}
	return m.input.history.newer(&m.input.composer)
}

func (m *model) escape() tea.Cmd {
	if m.thread.state == stateDisconnected {
		m.showRecovery(recovery{detail: m.conn.lost, action: m.connectionAction()})
		return nil
	}
	if !m.turnLive() {
		if m.thread.state == stateIdle {
			return m.idleEscape()
		}
		return m.interrupt()
	}
	if _, waiting := m.retryRemaining(); waiting || m.hint.pending == "interrupt" {
		m.clearHint()
		return m.interrupt()
	}
	return m.setHint("Esc again to interrupt", "interrupt")
}

func (m *model) loseConnection(cause error) {
	m.setState(stateDisconnected)
	r := m.connectionRecovery(failureCause(cause))
	m.conn.lost = r.detail
	m.clearActiveTimers()
	m.clearHint()
	m.abandonApprovals(fmt.Errorf("connection lost: %w", cause))
	m.showRecovery(r)
}

func (m *model) idleEscape() tea.Cmd {
	if !textinput.Blank(m.input.composer.Value()) {
		m.quietNotice("idle, draft kept")
		return nil
	}
	if m.thread.id == "" {
		return nil
	}
	if m.hint.pending == "rewind" {
		m.clearHint()
		return m.rewindCommand()
	}
	return m.setHint("Esc again to rewind", "rewind")
}

func (m *model) clearGuard() {
	if m.hint.pending != "" {
		m.clearHint()
	}
}

func (m *model) quit() {
	m.closeReview()
	m.leaving = true
	m.quitting = true
	m.clearActiveTimers()
	if seq := m.kittyCleanupSequence(); seq != "" {
		m.out.pending = append(m.out.pending, pendingRow{text: seq})
	}
	m.guardCommit("exit", []string{m.exitLine()})
}

func (m *model) exitLine() string {
	if m.thread.id == "" {
		return "No thread was started"
	}
	command := m.conn.product
	if m.conn.remote != "" {
		command = "dalgona --remote " + sanitizeText(m.conn.remote)
	} else if m.conn.machine != "" {
		command = "dalgona --local"
	}
	return fmt.Sprintf("Thread %s saved%sresume with %s --resume %s", sanitizeText(m.thread.title), m.iconSet().separator, command, sanitizeText(m.thread.id))
}

func (m *model) dockInFlight() bool {
	anchor := m.anchorState()
	return m.screen.height > 0 && (anchor.moving || anchor.querying)
}

func (m *model) finishQuit() tea.Cmd {
	if !m.quitting || m.dockInFlight() {
		return nil
	}
	if m.screen.height == 0 || (!m.out.printing && !m.out.settling && len(m.out.pending) == 0 && len(m.out.held) == 0) {
		return tea.Quit
	}
	return nil
}

func (m *model) suspend() {
	m.closeReview()
	m.leaving = true
	m.suspending = true
}

func (m *model) finishSuspend() tea.Cmd {
	if !m.suspending || m.dockInFlight() {
		return nil
	}
	if m.screen.height == 0 || (!m.out.printing && len(m.out.pending) == 0 && len(m.out.held) == 0) {
		m.suspending = false
		return tea.Suspend
	}
	return nil
}

func (m *model) updatePasteState(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.PasteStartMsg:
		m.input.pasting = true
		return true
	case tea.PasteEndMsg:
		m.input.pasting = false
		m.rearmOpenDecision()
		return true
	case terminalPasteRefused:
		m.rearmOpenDecision()
		m.errorf("Paste exceeds the 1 MiB limit. Save it to a file and mention it with @path.")
		return true
	}
	return false
}

func (m *model) noteSteerPaste(msg tea.Msg) {
	if _, ok := msg.(tea.PasteMsg); ok && m.approvalSteerable() && m.composerHasDraft() {
		m.approvals[0].steer = true
		m.approvals[0].armedAt = m.now()
	}
}

func (m *model) updateComposer(msg tea.Msg) tea.Cmd {
	if m.updatePasteState(msg) {
		return nil
	}
	var imageCmd tea.Cmd
	if paste, ok := msg.(tea.PasteMsg); ok {
		cmd, handled := m.handlePasteMsg(paste)
		if handled {
			return cmd
		}
		imageCmd = cmd
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && m.refuseComposerText(key.Text) {
		return nil
	}
	updated, command := m.input.composer.Update(&m.screen, msg)
	m.input.composer = updated
	m.noteSteerPaste(msg)
	return tea.Batch(command, m.syncPopup(typedText(msg)), imageCmd)
}

func (m *model) handlePasteMsg(paste tea.PasteMsg) (tea.Cmd, bool) {
	if len(paste.Content) > pasteLimit {
		m.rearmOpenDecision()
		m.noticef("paste is %s; limit: 1 MiB; save it to a file and mention it with @path", overLimitSize(len(paste.Content), pasteLimit))
		return nil, true
	}
	if m.review != nil {
		m.rearmOpenDecision()
		return nil, true
	}
	if m.panelCommandFocused() && m.panelOpen() {
		m.rearmOpenDecision()
		return nil, m.refuseComposerText(paste.Content)
	}
	if card := m.activeAsk(); card != nil {
		return nil, m.pasteAsk(card, paste.Content)
	}
	if m.pasteField(paste.Content) {
		m.rearmOpenDecision()
		return nil, true
	}
	if m.composerInputBlocked() {
		m.rearmOpenDecision()
		return nil, true
	}
	if m.textMode() == inputPrompt {
		return m.imagePasteCmd(paste.Content, m.input.composer.cursor), false
	}
	return nil, false
}

func (m *model) pasteField(text string) bool {
	switch m.textMode() {
	case inputFilter:
		if m.typeIntoField(text) {
			m.list.cursor, m.list.scroll = 0, 0
		}
	case inputTarget, inputAnswer, inputAPIKey, inputInfo:
		m.typeIntoField(text)
	case inputPrompt, inputShell:
		if m.pasteSettingField(text) {
			return true
		}
		return m.refuseComposerText(text)
	}
	return true
}

func (m *model) refuseComposerText(text string) bool {
	if err := (textinput.Field{Name: "paste"}).Check(text); err != nil {
		m.refuseInsert(fieldNames[m.textMode()], err)
		return true
	}
	return false
}

var fieldNames = map[inputMode]string{
	inputPrompt: "Prompt", inputShell: "Shell command", inputFilter: "Filter",
	inputTarget: "Review target", inputAnswer: "Answer", inputAPIKey: "API key",
	inputInfo: "Input",
}

func (m *model) typeIntoField(text string) bool {
	if err := m.input.field.insert(text); err != nil {
		m.refuseInsert(fieldNames[m.textMode()], err)
		return false
	}
	return true
}

func (m *model) refuseInsert(name string, err error) {
	textErr, _ := errors.AsType[*textinput.Error](err)
	switch textErr.Reason {
	case textinput.LineBreakNotAllowed:
		m.noticef("%s takes one line; nothing was inserted", name)
	case textinput.TextTooLarge:
		m.noticef("%s holds at most %d characters; nothing was inserted", name, m.input.field.limit)
	case textinput.DisallowedControl:
		m.noticef("%s cannot hold NUL; nothing was inserted", name)
	case textinput.InvalidEncoding, textinput.InvalidOffset:
		m.noticef("%s needs valid UTF-8; nothing was inserted", name)
	}
}

func (m model) View() tea.View {
	return m.inlineView(m.frame())
}

func (m model) rawFrame() tea.View {
	if m.out.printing {
		return m.out.frozen
	}
	return m.liveFrame()
}

func (m model) liveFrame() tea.View {
	switch {
	case m.leaving:
		view := tea.NewView(" ")
		view.ProgramStatus = &tea.ProgramStatus{State: tea.ProgramStateIdle}
		return view
	case !m.out.started:
		view := tea.NewView("")
		view.ReportFocus = true
		return view
	case m.review != nil && m.machines == nil:
		view := tea.NewView(m.reviewView())
		view.AltScreen = true
		view.ReportFocus = true
		return view
	default:
		view := m.dockView()
		if m.caretLanding() {
			view.Cursor = nil
		}
		view.Content = guardInlineOutput(m.screen.emit(view.Content))
		m.placeWelcomeMark(&view)
		return view
	}
}

func (m model) withFrameMeta(view tea.View) tea.View {
	view.MouseMode = tea.MouseModeNone
	if !m.leaving && m.mouseEnabled {
		view.MouseMode = tea.MouseModeCellMotion
	}
	view.ReportFocus = true
	view.WindowTitle = m.windowTitle()
	return view
}

func (m model) frame() tea.View {
	return m.withFrameMeta(m.rawFrame())
}

func (m *model) noticef(format string, args ...any) {
	m.notice = sanitizeText(fmt.Sprintf(format, args...))
	m.noticeAction = ""
	m.noticeError = false
	m.noticeRetry = false
}

func (m *model) errorf(format string, args ...any) {
	m.noticef(format, args...)
	m.noticeError = true
}

func (m *model) commitOverflowNotice() {
	if m.notice == "" || !m.noticeShown() {
		return
	}
	m.noticePrinted = m.commitOverflow(m.notice, m.noticeLine(), m.noticeError)
}

func (m *model) commitOverflow(text, line string, failed bool) bool {
	if m.screen.cells(line) <= m.liveFreeWidth() {
		return false
	}
	var paint func(string) string
	if failed {
		paint = func(part string) string { return m.screen.theme.paintBold(roleFailedText, part) }
	}
	m.guardCommit(fmt.Sprintf("note:%d", m.noticeN), append(m.gutterRows(text, paint), ""))
	m.noticeN++
	return true
}

func (m *model) applyModeReport(msg tea.ModeReportMsg) {
	if msg.Mode != ansi.ModeUnicodeCore {
		return
	}
	if msg.Value == ansi.ModeReset || msg.Value == ansi.ModeSet || msg.Value == ansi.ModePermanentlySet {
		m.screen.method = ansi.GraphemeWidth
		m.fitReview()
	}
}
