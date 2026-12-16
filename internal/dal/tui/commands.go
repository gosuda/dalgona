package tui

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	requestTimeout   = 30 * time.Second
	maxFollowups     = 32
	promptInputLimit = 15 << 20
	interruptNotice  = "interrupt requested; wait for turn completion before sending"
)

func requestContext(done <-chan struct{}) (context.Context, context.CancelFunc) {
	return boundedContext(done, requestTimeout)
}

func boundedContext(done <-chan struct{}, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if done == nil {
		return ctx, cancel
	}
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (m *model) call(op, method string, params, result any, text string) tea.Cmd {
	reply := resultMsg{op: op, value: result, text: text}
	if m.conn.startup == startupModel && m.pendingState().target == "" {
		switch op {
		case "modelSet", "modelEffort", "presetSet":
			reply.seq = m.resetPendingResume("")
		}
	}
	return m.callRPC(method, params, reply)
}

func (m *model) callTurnStart(op string, params rpc.TurnStartParams, prompt followup) tea.Cmd {
	reply := resultMsg{op: op, value: new(rpc.TurnStartResponse), text: prompt.text, verbatim: prompt.verbatim, approval: approvalFromPolicy(params.ApprovalPolicy)}
	return m.callRPC("turn/start", params, reply)
}

func (m *model) callState(op, method string, params, state any, text string) tea.Cmd {
	return m.callRPCResult(method, params, nil, resultMsg{op: op, value: state, text: text})
}

func (m *model) callRPC(method string, params any, reply resultMsg) tea.Cmd {
	return m.callRPCResult(method, params, reply.value, reply)
}

func (m *model) callRPCResult(method string, params, decodeTarget any, reply resultMsg) tea.Cmd {
	client, done := m.conn.client, m.conn.done
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			reply.err = errors.New("rpc client is not connected")
			return reply
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		reply.err = client.Call(ctx, method, params, decodeTarget)
		return reply
	})
}

func clientVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	return cmp.Or(info.Main.Version, "(devel)")
}

func (m *model) readCapabilities() tea.Cmd {
	return m.call("capabilities", "dalgona/capabilities/read", struct{}{}, new(rpc.Capabilities), "")
}

func (m *model) loadKeywords() tea.Cmd {
	var keywords []keyword
	return m.call("keywords", "dalgona/keywords/list", rpc.DalgonaKeywordsListParams{}, &keywords, "")
}

type settingValue struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

type settingsReply struct {
	Settings []settingValue `json:"settings"`
	revision uint64
}

func (m *model) readSettings() tea.Cmd {
	if p := m.settings; p != nil {
		p.load, p.version = settingsQueued, ""
		return m.syncSettings()
	}
	m.prefsSeq++
	reply := settingsReply{revision: m.prefsSeq}
	return m.call("settings", "dalgona/settings/read", struct{}{}, &reply, "")
}

func (m *model) applySettings(value any) tea.Cmd {
	switch reply := value.(type) {
	case *settingsReply:
		if reply.revision != 0 && reply.revision != m.prefsSeq {
			return nil
		}
		if p := m.settings; p != nil {
			m.showSettings(p.saved)
		}
		m.applySettingValues(reply.Settings)
		if p := m.settings; p != nil {
			p.startup = m.savedSettings()
			m.showPreview(p)
		}
	case *panelSettingsReply:
		if reply.panel != m.settings {
			return nil
		}
		m.prefsSeq++
		m.refreshSettings(reply)
	default:
		return m.unexpectedResult("settings")
	}
	m.screen.iconsSetting = cmp.Or(m.screen.iconsSetting, "auto")
	m.screen.setTheme()
	m.syncMotion()
	return m.requestKittyFont()
}

func (m *model) applySetting(setting settingValue) {
	switch setting.Key {
	case "theme":
		if text, ok := setting.Value.(string); ok {
			m.screen.themeSetting = text
		}
	case "icons", "verbosity":
		if text, ok := setting.Value.(string); ok {
			m.showSetting(setting.Key, text)
		}
	case "reduce_motion":
		if reduced, ok := setting.Value.(bool); ok {
			m.screen.reduceMotion = reduced
		}
	case "statusHide":
		m.setStatusHide(setting.Value)
	default:
		m.rememberSetting(setting)
	}
}

func (m *model) applyNotifications(setting settingValue) {
	if setting.Key != "notifications" {
		return
	}
	if on, ok := setting.Value.(bool); ok {
		m.screen.notifications = on
	}
}

func (m *model) loadLevels() tea.Cmd {
	return m.call("levels", "model/list", rpc.ModelListParams{}, new(rpc.ModelListResponse), "")
}

type startupPhase uint8

const (
	startupNone startupPhase = iota
	startupInitial
	startupSignIn
	startupModel
	startupOpening
	startupFailed
)

func (m *model) startupWord() string {
	switch m.conn.startup {
	case startupInitial, startupOpening:
		return "Starting"
	case startupSignIn:
		return "Sign in"
	case startupModel:
		return "Setup"
	case startupFailed:
		return "Failed"
	case startupNone:
		if m.conn.machinePhase == "connected" {
			return "Setup"
		}
	}
	return ""
}

func (m *model) startThread() tea.Cmd {
	if m.conn.opts.Latest {
		return m.callSeq(m.resetPendingResume(""), "latest", "thread/list", rpc.ThreadListParams{Limit: 1}, new(rpc.ThreadListResponse))
	}
	if m.conn.opts.ThreadID != "" {
		return m.resumeThread(m.conn.opts.ThreadID)
	}
	command := m.newThread()
	m.conn.startup = startupInitial
	return command
}

func (m *model) newThread() tea.Cmd {
	if m.thread.id == "" {
		m.conn.startup = startupOpening
	}
	sandbox := cmp.Or(m.conn.opts.Sandbox, m.prefs["sandbox.mode"], "workspace-write")
	params := rpc.ThreadStartParams{
		Model:          m.thread.modelName,
		ApprovalPolicy: approvalPolicy(m.conn.opts.Approval),
		Sandbox:        sandboxPolicy(sandbox),
		Cwd:            m.conn.opts.Cwd,
	}
	reply := resultMsg{op: "new", seq: m.resetPendingResume(""), value: new(rpc.ThreadStartResponse), sandbox: sandbox}
	return m.callRPC("thread/start", params, reply)
}

func approvalPolicy(mode string) string {
	switch mode {
	case "yolo":
		return "never"
	case "ask":
		return "untrusted"
	case "auto":
		return "on-request"
	}
	return ""
}

func approvalFromPolicy(policy string) string {
	switch policy {
	case "never":
		return "yolo"
	case "untrusted":
		return "ask"
	case "on-request", "on-failure":
		return "auto"
	}
	return ""
}

func sandboxPolicy(mode string) string {
	if mode == "off" {
		return "danger-full-access"
	}
	return mode
}

func (m *model) submitPrompt() tea.Cmd {
	composer := m.input.composer
	text := composer.Expanded()
	if textinput.Blank(text) {
		text = ""
	}
	images := composer.images()
	if command, done := m.submitEmpty(text, images); done {
		return command
	}
	text, command, done := m.slashSubmit(composer, text)
	if done {
		return command
	}
	if m.machineOffline() {
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	items := promptInput(text, images)
	if m.turnActiveState() {
		return m.sendSteer(text, items)
	}
	return m.sendPrompt(text, items)
}

func (m *model) submitEmpty(text string, images []chip) (tea.Cmd, bool) {
	if text != "" || len(images) != 0 {
		return nil, false
	}
	if len(m.input.composer.chips) != 0 {
		return nil, true
	}
	return m.startQueuedFollowup(), true
}

func (m *model) slashSubmit(composer editor, text string) (string, tea.Cmd, bool) {
	if !composer.readsSlash() {
		return text, nil, false
	}
	name, arg, kind := composer.slashParts()
	switch kind {
	case slashCommand:
		if exactCommands[name] && (arg != "" || len(composer.chips) > 0) {
			m.noticef("usage: /%s", name)
			return "", nil, true
		}
		m.input.composer.SetValue("")
		listSeq := m.listSeq
		command := m.executeSlash(name, arg)
		if m.supersedesStartupLogin(name, command, listSeq) {
			m.conn.loginHandled = true
		}
		return "", command, true
	case slashUnknown:
		m.noticef("unknown command /%s; start with // to send it as a prompt", name)
		return "", nil, true
	case slashPrompt:
		return arg, nil, false
	}
	return text, nil, false
}

func (m *model) supersedesStartupLogin(name string, command tea.Cmd, previousList int) bool {
	if m.conn.startup != startupInitial && m.conn.startup != startupSignIn {
		return false
	}
	if command == nil || m.panelOpen() {
		return false
	}
	switch name {
	case "model", "preset", "machines":
		return true
	}
	return m.listSeq != previousList || m.pendingState().target != ""
}

func (m *model) sendPrompt(text string, items []rpc.InputItem) tea.Cmd {
	params := m.promptStart(items)
	if !m.promptFits("turn/start", params, items) {
		return nil
	}
	m.acceptComposer()
	m.input.history.add(text, "")
	m.resetCandyTurn()
	m.setState(stateRunning)
	m.thread.turnStartedAt = m.now()
	m.thread.turnSent = true
	return m.callTurnStart("send", params, followup{text: text})
}

func (m *model) sendSteer(text string, items []rpc.InputItem) tea.Cmd {
	params := rpc.TurnSteerParams{ThreadID: m.thread.id, ExpectedTurnID: m.thread.turnID, Input: items}
	response := new(rpc.TurnSteerResponse)
	reply := resultMsg{op: "steer", text: text, value: response}
	if card := m.currentTurnAsk(); card != nil {
		reply.value = requestKey{card.threadID, card.requestID}
		reply.seq = card.ask.inputSeq
		params.ExpectedTurnID = cmp.Or(params.ExpectedTurnID, card.params.TurnID)
	}
	if m.thread.state == stateAwaitingInput && params.ExpectedTurnID == "" {
		m.noticef("Waiting for the active turn ID. Your draft is still in the composer.")
		return nil
	}
	if !m.promptFits("turn/steer", params, items) {
		return nil
	}
	m.acceptComposer()
	m.input.history.add(text, params.ExpectedTurnID)
	return m.callRPCResult("turn/steer", params, response, reply)
}

func (m *model) acceptComposer() {
	m.input.composer.SetValue("")
	m.input.history.rewind()
	m.clearWorkspaceDraft()
}

func turnSandboxPolicy(mode string) *rpc.SandboxPolicy {
	switch mode {
	case "off":
		return &rpc.SandboxPolicy{Type: "dangerFullAccess"}
	case "read-only":
		return &rpc.SandboxPolicy{Type: "readOnly"}
	case "workspace-write":
		return &rpc.SandboxPolicy{Type: "workspaceWrite"}
	}
	return nil
}

func turnEffort(effort string) string {
	if effort == "default" {
		return ""
	}
	return effort
}

func (m *model) promptStart(items []rpc.InputItem) rpc.TurnStartParams {
	return rpc.TurnStartParams{
		ThreadID:       m.thread.id,
		Input:          items,
		Model:          m.thread.modelName,
		Effort:         turnEffort(m.thread.effort),
		ApprovalPolicy: approvalPolicy(m.thread.approvalMode),
		SandboxPolicy:  turnSandboxPolicy(m.thread.sandbox),
	}
}

func (m *model) promptFits(method string, params any, items []rpc.InputItem) bool {
	data, err := json.Marshal(items)
	if err != nil {
		m.errorf("Prompt encoding failed: %s. Reduce the draft or remove an attachment.", failureCause(err))
		return false
	}
	if len(data) > promptInputLimit {
		m.errorf("Send failed: prompt input exceeds 15 MiB of encoded JSON. Reduce the draft or remove an attachment.")
		return false
	}
	if err := rpc.ValidateCallFrame(method, params); err != nil {
		m.errorf("Send failed: %s. Reduce the draft or remove an attachment.", failureCause(err))
		return false
	}
	return true
}

func textInput(text string) []rpc.InputItem {
	return []rpc.InputItem{{Type: "text", Text: text}}
}

func promptInput(text string, images []chip) []rpc.InputItem {
	var items []rpc.InputItem
	if text != "" {
		items = append(items, rpc.InputItem{Type: "text", Text: text})
	}
	for _, ch := range images {
		items = append(items, rpc.InputItem{Type: "image", URL: ch.image})
	}
	return items
}

func (m *model) queueFollowup() tea.Cmd {
	if m.slashTakesPriority() {
		return m.slashEnter()
	}
	composer := m.input.composer
	text := composer.Expanded()
	held := len(composer.images()) != 0
	if textinput.Blank(text) && !held {
		return nil
	}
	if held {
		m.noticef("a follow-up cannot hold an image; press Enter to send the draft or remove the image")
		return nil
	}
	if len(m.queue) >= maxFollowups {
		m.noticef("follow-up queue is full (%d); wait for the active turn or press Esc", maxFollowups)
		return nil
	}
	items := textInput(text)
	if !m.promptFits("turn/start", m.promptStart(items), items) {
		return nil
	}
	m.queue = append(m.queue, followup{text: text, verbatim: m.input.composer.sendsPastedSlash(text)})
	m.syncQueue()
	m.input.composer.SetValue("")
	m.noticef("queued follow-up %d of %d", len(m.queue), maxFollowups)
	if m.thread.state == stateIdle {
		return m.startQueuedFollowup()
	}
	return nil
}

func (m *model) slashTakesPriority() bool {
	c := m.input.composer
	if !c.readsSlash() {
		return false
	}
	if busyWord(m.thread.state) == "" {
		return true
	}
	start := c.slashStart() + 1
	return exactCommands[string(c.text[start:slashTokenEnd(c, start)])]
}

func (m *model) slashEnter() tea.Cmd {
	if m.popupShown() {
		if command, handled := m.popupEnter(m.input.popup); handled {
			return command
		}
	}
	return m.enterPrompt()
}

func (m *model) enterPrompt() tea.Cmd {
	if m.input.composer.continueLine() {
		return nil
	}
	return m.submitPrompt()
}

func (m *model) dequeueFollowup() {
	last := len(m.queue) - 1
	next := m.queue[last]
	m.queue = m.queue[:last]
	m.syncQueue()
	m.input.composer.recall(next.text, next.verbatim)
}

func (m *model) startQueuedFollowup() tea.Cmd {
	if m.machineOffline() {
		return nil
	}
	if len(m.queue) == 0 || m.turnLive() {
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	next := m.queue[0]
	items := textInput(next.text)
	params := m.promptStart(items)
	if err := rpc.ValidateCallFrame("turn/start", params); err != nil {
		m.errorf("Follow-up failed: %s. Use Alt+Up or the queue to edit the draft.", failureCause(err))
		return nil
	}
	m.queue = m.queue[1:]
	m.input.history.add(next.text, "")
	m.syncQueue()
	m.resetCandyTurn()
	m.setState(stateRunning)
	m.thread.turnStartedAt = m.now()
	m.thread.turnSent = true
	return m.callTurnStart("followup", params, next)
}

func (m *model) interrupt() tea.Cmd {
	if busyWord(m.thread.state) == "" {
		m.quietNotice(quietWord(m.thread.state))
		return nil
	}
	m.noticef(interruptNotice)
	m.thread.interruptPending = m.thread.turnSent && m.thread.turnID == ""
	return m.interruptTurn(m.thread.id, m.thread.turnID)
}

func (m *model) interruptTurn(threadID, turnID string) tea.Cmd {
	if turnID == "" {
		return nil
	}
	params := rpc.TurnInterruptParams{ThreadID: threadID, TurnID: turnID}
	return m.callRPC("turn/interrupt", params, resultMsg{op: "interrupt", text: threadID, turnID: turnID})
}

func (m *model) quietNotice(word string) {
	m.noticef("%s; nothing to interrupt", word)
}

func quietWord(state string) string {
	if state == stateUnknown {
		return "outcome unknown"
	}
	if state == stateIdle {
		return "idle"
	}
	return strings.ToLower(stateWord(state, ""))
}

func (m *model) applyResult(msg resultMsg) tea.Cmd {
	if msg.op == "mentionRoles" {
		m.applyMentionRoles(msg)
		return nil
	}
	if cmd, handled := m.applyLoginResult(msg); handled {
		return cmd
	}
	if cmd, handled := m.applyPreludeResult(msg); handled {
		return cmd
	}
	if cmd, handled := m.applyHumaneResult(msg); handled {
		return cmd
	}
	if msg.err != nil {
		return m.applyResultError(msg)
	}
	return m.applySuccessResult(msg)
}

func (m *model) applyPreludeResult(msg resultMsg) (tea.Cmd, bool) {
	switch {
	case msg.op == "levels":
		m.applyLevels(msg)
		return nil, true
	case msg.op == "capabilities":
		m.applyCapabilities(msg)
		return nil, true
	case msg.op == "sandboxInspect":
		m.applyCapabilities(msg)
		m.commitSandboxInspect()
		return nil, true
	case msg.op == "parentMeta":
		m.applyParentMeta(msg)
		return nil, true
	case strings.HasPrefix(msg.op, "advisor"):
		return m.applyAdvisorResult(msg), true
	case msg.op == "mailStatus" || msg.op == "mailSet":
		return m.applyMailResult(msg), true
	case m.stalePreludeThread(msg):
		return nil, true
	}
	return m.failPreludeInitialize(msg)
}

func (m *model) stalePreludeThread(msg resultMsg) bool {
	switch msg.op {
	case confirmClear:
		return msg.text != m.thread.id || msg.value != m.thread.turnRevision
	case "new", "fork", "latest", "sandboxStatus", "modelSet", "modelEffort", "presetSet":
		return msg.seq != 0 && msg.seq != m.pendingState().seq
	default:
		return false
	}
}

func (m *model) failPreludeInitialize(msg resultMsg) (tea.Cmd, bool) {
	if msg.op != "initialize" || msg.err == nil {
		return nil, false
	}
	flat := strings.Join(strings.Fields(failureCause(msg.err)), " ")
	m.commit("welcome", []string{m.screen.fit(sanitizeText("Could not start: "+flat+". Press Ctrl+C to exit."), terminalWidth(m.screen.width))})
	return nil, true
}

func (m *model) applySuccessResult(msg resultMsg) tea.Cmd {
	switch msg.op {
	case "keywords", "models", "threads", "tree", "revertTree", "forkTree", "rewindTree", "resumed", "new", "fork", "recipeRun", "sandboxStatus":
		return m.applyDataResult(msg)
	case "send", "followup":
		return m.applyTurnAccepted(msg)
	case "initialize":
		return m.applyInitialize(msg.value)
	case "latest":
		return m.applyLatestResult(msg)
	case "settings", "settingsSave", "modelSet", "modelEffort":
		return m.applyConfigResult(msg)
	case "rewind":
		m.applyRewind(msg.text)
		return nil
	case confirmClear:
		m.thread.usage.EstimatedContextTokens = new(int)
		m.noticef("context cleared; thread history kept")
		return nil
	case copyKind, "copyLatest":
		return m.applyCopy(msg)
	}
	return m.applyConfirmation(msg)
}

func (m *model) applyLatestResult(msg resultMsg) tea.Cmd {
	result, ok := msg.value.(*rpc.ThreadListResponse)
	if !ok {
		return m.unexpectedResult("thread list")
	}
	if len(result.Data) == 0 {
		m.errorf("No earlier thread on this machine; use /new to start one")
		return nil
	}
	return m.resumeThread(result.Data[0].ID)
}

func (m *model) applyConfigResult(msg resultMsg) tea.Cmd {
	if msg.op == "settings" {
		return m.applySettings(msg.value)
	}
	if msg.op == "modelSet" || msg.op == "modelEffort" {
		if next := m.applyModelResult(msg); next != nil {
			return next
		}
		return m.startConfiguredThread(m.thread.modelName)
	}
	return m.applySettingsSaved(msg)
}

func (m *model) applyInitialize(value any) tea.Cmd {
	result, ok := value.(*rpc.InitializeResult)
	if !ok {
		return m.unexpectedResult("initialize")
	}
	m.setServerInfo(result)
	m.commitWelcome()
	return nil
}

func (m *model) setServerInfo(result *rpc.InitializeResult) {
	product, version, _ := strings.Cut(result.UserAgent, "/")
	m.conn.product = sanitizeText(product)
	m.conn.version = sanitizeText(version)
	m.conn.platformFamily = sanitizeText(result.PlatformFamily)
}

func (m *model) welcomeLines(modelName string) []string {
	const directoryReserve = 12
	s := &m.screen
	width := terminalWidth(s.width)
	name := s.fit(singleLine(m.conn.product), width)
	room := width - s.cells(name)
	cwd := s.expand(strings.ReplaceAll(sanitizeText(displayCwd(m.workDir())), "\n", `\n`))
	limit := max(0, room-1)
	if cwd != "" {
		limit = max(0, room-min(directoryReserve, s.cells(cwd)+4))
	}
	details := s.fit(strings.Join(nonEmpty(singleLine(m.conn.version), singleLine(modelName)), s.iconSet().separator), limit)
	sep := " "
	if details != "" {
		details = " " + details
		sep = s.iconSet().separator
	}
	if tail := s.welcomeDirectory(cwd, room-s.cells(details+sep)); tail != "" {
		details += sep + tail
	}
	return []string{s.theme.paintBold(roleText, name) + s.theme.paint(roleDim, details)}
}

func (s *screenState) welcomeDirectory(path string, room int) string {
	if s.cells(path) <= room {
		return path
	}
	if room < 3 {
		return ""
	}
	room -= 3
	start := len(path)
	for start > 0 {
		i := strings.LastIndexByte(path[:start], filepath.Separator)
		if i < 0 {
			break
		}
		room -= s.cells(path[i:start])
		if room < 0 {
			break
		}
		start = i
	}
	return "..." + path[start:]
}

func (m *model) workDir() string {
	if m.thread.id != "" {
		return m.thread.cwd
	}
	return m.conn.opts.Cwd
}

func displayCwd(cwd string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return cwd
	}
	if rest, ok := strings.CutPrefix(cwd, home); ok && (rest == "" || rest[0] == filepath.Separator) {
		return "~" + rest
	}
	return cwd
}

func (m *model) applyLevels(msg resultMsg) {
	response, ok := msg.value.(*rpc.ModelListResponse)
	if !ok || msg.err != nil {
		return
	}
	m.rememberLevels(response.Data)
}

type resumedThread struct {
	rpc.ThreadReadResponse
	effort          string
	turnEffort      *string
	turnEffortAuto  bool
	turnRevision    *uint64
	approval        string
	sandbox         string
	sandboxFallback *rpc.SandboxFallback
	model           string
	cwd             string
	resumeSeq       int
}

func (m *model) applyDataResult(msg resultMsg) tea.Cmd {
	switch msg.op {
	case "keywords":
		return m.applyKeywords(msg.value)
	case "models", "threads", "tree", "revertTree", "forkTree", "rewindTree":
		return m.applyListReply(msg)
	case "resumed":
		return m.applyResumed(msg.value)
	case "new":
		return m.applyNewThread(msg)
	case "fork":
		return m.applyForked(msg.value)
	case "recipeRun":
		return m.applyRecipeRun(msg)
	case "sandboxStatus":
		return m.applySandboxStatus(msg.value)
	default:
		return nil
	}
}

func (m *model) applyConfirmation(msg resultMsg) tea.Cmd {
	switch msg.op {
	case "interrupt":
		return m.applyInterrupt(msg)
	case "review":
		m.finishReview()
	case "compact":
		m.noticef("compaction started; wait for the context compaction item")
	case "revert":
		m.noticef("files changed by later turns are not reverted")
	case "leaf":
		m.noticef("active branch changed; files changed by later turns are not reverted")
	case "steer":
		m.noticef("New instruction accepted.")
	case "rename":
		m.noticef("thread renamed to %s", msg.text)
	}
	return nil
}

func (m *model) startConfiguredThread(modelName string) tea.Cmd {
	if m.conn.startup != startupModel || modelName == "" || m.thread.id != "" || m.pendingState().target != "" {
		return nil
	}
	m.thread.modelName = modelName
	return m.newThread()
}

func (m *model) applyInterrupt(msg resultMsg) tea.Cmd {
	if msg.text != m.thread.id || msg.turnID != m.thread.turnID {
		return nil
	}
	m.setState(stateInterrupted)
	m.noticef(interruptNotice)
	return nil
}

func (m *model) applyRewind(prompt string) {
	if !m.input.composer.empty() {
		m.noticef("Rewound; the editor holds a draft, so the prompt was not restored")
		return
	}
	m.input.composer.recall(prompt, slashStart([]rune(prompt)) >= 0)
}

func (m *model) panelFailed(msg resultMsg) bool {
	return m.saveFailed(msg) || m.settingsFailed(msg) || m.reviewFailed(msg)
}

func (m *model) applyResultError(msg resultMsg) tea.Cmd {
	if msg.op == "resumed" && m.concludePendingResume(msg.seq) {
		return nil
	}
	if msg.op == "interrupt" {
		if msg.turnID == "" || msg.turnID == m.thread.turnID {
			m.errorf("Interrupt failed: %s. If the turn is still running, press Esc twice.", failureCause(msg.err))
		}
		return nil
	}
	if m.panelFailed(msg) || m.uncertainPrompt(msg) {
		return nil
	}
	return m.promptFailure(msg)
}

func (m *model) promptFailure(msg resultMsg) tea.Cmd {
	m.restorePrompt(msg)
	if msg.op == "new" {
		return m.threadStartFailure(msg.err)
	}
	cause := failureCause(msg.err)
	switch msg.op {
	case "keywords":
		m.errorf("Keyword highlighting failed: %s. You can send prompts. Restart to retry.", cause)
	case "resumed":
		m.errorf("Resume failed: %s. Run /resume to pick a thread, or /new.", cause)
	case "send", "steer", "followup":
		data, _ := rpc.ErrorDataOf(msg.err)
		m.showRecovery(m.promptRecovery(operationLabels[msg.op], cause, data.Stage))
	default:
		m.errorf("%s failed: %s. Retry, use %s, or start a thread with /new.", cmp.Or(operationLabels[msg.op], "Request"), cause, m.resumeHint())
	}
	return nil
}

func (m *model) threadStartFailure(err error) tea.Cmd {
	cause := failureCause(err)
	initial := m.conn.startup == startupInitial
	if m.thread.id == "" {
		m.conn.startup = startupFailed
		m.resetPendingResume("")
	}
	if cause != "agent: no model is configured; pick one with /model" {
		data, _ := rpc.ErrorDataOf(err)
		r := m.providerRecovery(cause, data.Stage)
		if r.action == "" {
			r = recovery{detail: "Use /new to try again.", action: "/new to try again"}
		}
		r.detail = "New thread failed: " + singleLine(cause) + ". " + r.detail
		m.showRecovery(r)
		return nil
	}
	if !initial {
		m.errorf("New thread failed: no model is configured. Choose one with /model or select a preset with /preset.")
		return nil
	}
	m.conn.startup = startupSignIn
	if m.startupLoginPending() {
		if command := m.offerStartupLogin(); command != nil {
			return command
		}
	}
	m.noticef("/login to sign in")
	return nil
}

func (m *model) restorePrompt(msg resultMsg) {
	switch msg.op {
	case "send", "steer":
		m.restoreComposer(msg.text)
		if card := m.currentTurnAsk(); card != nil && card.canRestoreSteer(msg, m.now()) {
			m.approvals[0].steer = true
		}
	case "followup":
		m.queue = append([]followup{{text: msg.text, verbatim: msg.verbatim}}, m.queue...)
		m.syncQueue()
	}
	if msg.op == "send" || msg.op == "followup" {
		m.setState(stateFailed)
		m.thread.turnStartedAt = time.Time{}
	}
}

var operationLabels = map[string]string{
	"tree": "Turn list", "revertTree": "Turn list", "rewindTree": "Turn list", "forkTree": "Turn list",
	"recipeRun": "Recipe run", "sandboxStatus": "Sandbox status", "send": "Send", "steer": "New instruction",
	"followup": "Follow-up", "models": "Model list", "threads": "Thread list", "latest": "Latest thread lookup",
	"new": "New thread", "fork": "Thread fork",
	"rewind": "Rewind", confirmClear: "Context reset", copyKind: "Copy", "copyLatest": "Copy", "review": "Review",
	"compact": "Compaction", "revert": "Revert", "leaf": "Branch change", "modelSet": "Model change",
	"modelEffort": "Effort change", "rename": "Thread rename",
}

func failureCause(err error) string {
	cause := err.Error()
	if wire, ok := errors.AsType[*rpc.RPCError](err); ok {
		cause = wire.Message
	}
	if rest, ok := strings.CutPrefix(cause, "rpc error -"); ok {
		code, message, found := strings.Cut(rest, ": ")
		if _, parseErr := strconv.ParseUint(code, 10, 64); found && parseErr == nil {
			cause = message
		}
	}
	return cmp.Or(strings.TrimSuffix(strings.TrimSpace(cause), "."), "unknown error")
}

func (m *model) restoreComposer(text string) {
	if text == "" {
		return
	}
	verbatim := slashStart([]rune(text)) >= 0
	current := m.input.composer.Expanded()
	if current != "" {
		text += "\n" + current
	}
	m.input.composer.recall(text, verbatim)
}

func (m *model) applyKeywords(value any) tea.Cmd {
	keywords, ok := value.(*[]keyword)
	if !ok {
		m.errorf("Keyword lookup failed: unexpected response. Restart to retry.")
		return nil
	}
	m.input.keywords = *keywords
	m.refreshKeywordsPanel()
	return nil
}

func (m *model) applyTurnAccepted(msg resultMsg) tea.Cmd {
	response, ok := msg.value.(*rpc.TurnStartResponse)
	if !ok {
		return m.unexpectedResult("accepted turn")
	}
	var interrupt tea.Cmd
	if !m.turnEnded(response.Turn.ID) {
		m.trackTurn(m.thread.id, response.Turn.ID)
		m.input.history.startTurn(response.Turn.ID)
		m.setState(stateRunning)
		if m.thread.interruptPending {
			interrupt = m.interrupt()
		}
	}
	if m.thread.sandboxMasked && msg.approval != "yolo" {
		params := rpc.ThreadReadParams{ThreadID: m.thread.id}
		return tea.Batch(interrupt, m.callSeq(m.pendingState().seq, "sandboxStatus", "thread/read", params, new(rpc.ThreadReadResponse)))
	}
	return interrupt
}

func (m *model) applyLogin(value any) tea.Cmd {
	status, ok := value.(*rpc.AuthStatus)
	if !ok {
		return m.unexpectedResult("login")
	}
	url, code := challengeFields(status.Challenge)
	if url == "" {
		return nil
	}
	notice := fmt.Sprintf("Open %s to sign in", url)
	if code != "" {
		notice += "; enter code " + code
	}
	m.noticef("%s; waiting for the provider to confirm", notice)
	return nil
}

func (m *model) unexpectedResult(name string) tea.Cmd {
	m.errorf("Request failed: unexpected %s response. Reconnect and retry.", name)
	return nil
}
