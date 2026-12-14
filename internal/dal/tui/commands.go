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
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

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
	return m.callRPC(method, params, resultMsg{op: op, value: result, text: text})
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
	m.screen.setTheme()
	return m.requestKittyFont()
}

func (m *model) applySetting(setting settingValue) {
	switch setting.Key {
	case "theme":
		if text, ok := setting.Value.(string); ok {
			m.screen.themeSetting = text
		}
	case "icons":
		if text, ok := setting.Value.(string); ok {
			m.screen.iconsSetting = text
		}
	case "verbosity":
		if text, ok := setting.Value.(string); ok {
			m.screen.verbosity = text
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

func (m *model) startThread() tea.Cmd {
	if m.conn.opts.Latest {
		return m.callSeq(m.resetPendingResume(""), "latest", "thread/list", rpc.ThreadListParams{Limit: 1}, new(rpc.ThreadListResponse))
	}
	if m.conn.opts.ThreadID != "" {
		return m.resumeThread(m.conn.opts.ThreadID)
	}
	return m.newThread()
}

func (m *model) newThread() tea.Cmd {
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
	if m.thread.state == stateRunning || m.thread.state == stateAwaitingApproval {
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
		return "", m.executeSlash(name, arg), true
	case slashUnknown:
		m.noticef("unknown command /%s; start with // to send it as a prompt", name)
		return "", nil, true
	case slashPrompt:
		return arg, nil, false
	}
	return text, nil, false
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
	if !m.promptFits("turn/steer", params, items) {
		return nil
	}
	m.acceptComposer()
	m.input.history.add(text, m.thread.turnID)
	return m.call("steer", "turn/steer", params, new(rpc.TurnSteerResponse), text)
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
	if state == stateIdle {
		return "idle"
	}
	return strings.ToLower(stateWord(state, 0))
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
	case "new", "fork", "latest", "sandboxStatus":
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
	case "settings", "settingsSave":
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
	return m.applySettingsSaved(msg)
}

func (m *model) applyInitialize(value any) tea.Cmd {
	result, ok := value.(*rpc.InitializeResult)
	if !ok {
		return m.unexpectedResult("initialize")
	}
	m.setServerInfo(result)
	m.commit("welcome", m.welcomeLines(m.thread.modelName))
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
	details := s.fit(strings.Join(nonEmpty(singleLine(m.conn.version), singleLine(modelName)), " · "), limit)
	sep := " "
	if details != "" {
		details = " " + details
		sep = " · "
	}
	if tail := s.welcomeDirectory(cwd, room-s.cells(details+sep)); tail != "" {
		details += sep + tail
	}
	return []string{lipgloss.NewStyle().Bold(true).Render(name) + lipgloss.NewStyle().Faint(true).Render(details)}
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

func (m *model) applyAdvisorResult(msg resultMsg) tea.Cmd {
	if msg.err != nil {
		m.advisorFailed(msg.err)
		return nil
	}
	states, _ := msg.value.(*[]rpc.AdvisorState)
	switch msg.op {
	case "advisorPanel":
		return m.applyAdvisorPanel(msg, states)
	case "advisorStatus":
		if states == nil {
			return m.unexpectedResult("advisor status")
		}
		m.noticef("%s", advisorStatusText(*states))
	case "advisorSet":
		m.advisorToggled(msg.text == "true")
	case "advisorReset":
		m.finishAdvisorList()
		m.noticef("advisor reset; it reviews the current branch at the next turn")
	}
	return nil
}

func (m *model) applyAdvisorPanel(msg resultMsg, states *[]rpc.AdvisorState) tea.Cmd {
	if m.staleListReply(msg) {
		return nil
	}
	if states == nil {
		return m.unexpectedResult("advisor status")
	}
	if len(*states) == 0 {
		m.noticef("%s", advisorStatusText(*states))
		return nil
	}
	m.openAdvisorList(*states)
	return nil
}

func (m *model) advisorFailed(err error) {
	if m.list != nil && m.list.kind == "advisor" {
		m.list.err = advisorFailure(err)
		return
	}
	m.errorf("%s", advisorFailure(err))
}

func (m *model) advisorToggled(enabled bool) {
	m.finishAdvisorList()
	if enabled {
		m.noticef("advisor on; it reviews after each turn")
		return
	}
	m.noticef("advisor off; run /advisor to turn it back on")
}

func advisorFailure(err error) string {
	if rpcErr, ok := errors.AsType[*rpc.RPCError](err); ok && rpcErr.Code == -32001 {
		return sanitizeText("advisor unavailable: " + rpcErr.Message + "; set [advisor] enabled = true in config.toml, then restart dalgona")
	}
	return sanitizeText(fmt.Sprintf("Advisor request failed: %s. Retry the /advisor command.", failureCause(err)))
}

func advisorStatusText(states []rpc.AdvisorState) string {
	if len(states) == 0 {
		return "no advisors configured; add [advisor] to config.toml"
	}
	lines := make([]string, 0, len(states))
	for _, state := range states {
		lines = append(lines, fmt.Sprintf("advisor %s · %s · %s · %d notes",
			state.Name, state.Status, cmp.Or(state.Model, "default model"), state.Notes))
	}
	return strings.Join(lines, "\n")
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
	case "modelSet", "modelEffort":
		return m.applyModelResult(msg)
	case "steer":
		m.noticef("New instruction accepted.")
	case "rename":
		m.noticef("thread renamed to %s", msg.text)
	}
	return nil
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
			m.errorf("Interrupt failed: %s. Press Esc twice to try again.", failureCause(msg.err))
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
	cause := failureCause(msg.err)
	if msg.op == "new" && cause == "agent: no model is configured; pick one with /model" {
		m.errorf("New thread failed: no model is configured. Choose one with /model or select a preset with /preset.")
		return nil
	}
	switch msg.op {
	case "keywords":
		m.errorf("Keyword highlighting failed: %s. You can send prompts. Restart to retry.", cause)
	case "resumed":
		m.errorf("Resume failed: %s. Run /resume to pick a thread, or /new.", cause)
	default:
		m.errorf("%s failed: %s. Retry, use %s, or start a thread with /new.", cmp.Or(operationLabels[msg.op], "Request"), cause, m.resumeHint())
	}
	return nil
}

func (m *model) uncertainPrompt(msg resultMsg) bool {
	if m.conn.link.Endpoint == "" || (msg.op != "send" && msg.op != "steer" && msg.op != "followup") {
		return false
	}
	if _, rejected := errors.AsType[*rpc.RPCError](msg.err); rejected {
		return false
	}
	m.setState(stateFailed)
	m.thread.turnStartedAt = time.Time{}
	m.errorf("%s outcome unknown; inspect the thread before sending again. The text is in history.", msg.op)
	return true
}

func (m *model) restorePrompt(msg resultMsg) {
	switch msg.op {
	case "send", "steer":
		m.restoreComposer(msg.text)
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

type turnItem struct {
	turn string
	item rpc.Item
}

func (m *model) applyResumed(value any) tea.Cmd {
	response, ok := value.(*resumedThread)
	if !ok {
		return m.unexpectedResult("resumed thread")
	}
	held, proceed := m.claimPendingResume(response)
	if !proceed {
		return nil
	}
	if response.turnRevision != nil && m.thread.id == response.Thread.ID && *response.turnRevision != m.thread.turnRevision {
		return nil
	}
	m.adoptResumed(response)
	cmd := m.replayResumed(response, held)
	return tea.Batch(cmd, m.loadParentMeta(m.thread.parentID), m.refreshThreadMentions())
}

func (m *model) claimPendingResume(response *resumedThread) ([]notificationMsg, bool) {
	p := m.pending
	if p == nil {
		return nil, true
	}
	if response.resumeSeq != 0 && response.resumeSeq != p.seq {
		return nil, false
	}
	var held []notificationMsg
	if p.target == response.Thread.ID {
		if p.failed {
			m.clearPendingResume()
			return nil, false
		}
		held = p.held
	}
	m.clearPendingResume()
	return held, true
}

func (m *model) adoptResumed(response *resumedThread) {
	reconnecting := !m.conn.threadOpen && m.thread.id == response.Thread.ID && m.conn.link.Endpoint != ""
	m.setThread(response.Thread.ID)
	m.conn.threadOpen = true
	m.thread.cwd = response.cwd
	m.thread.approvalMode = approvalFromPolicy(response.approval)
	m.adoptSandbox("", response.sandbox, response.EffectiveSandbox, response.sandboxFallback)
	m.thread.effort = response.effort
	m.thread.modelName = response.model
	m.thread.title = threadTitle(response.Thread)
	m.rememberThreadTitle(response.Thread.ID, m.thread.title)
	m.setThreadParent(response.Thread.ParentThreadID)
	m.noticeMoved(m.thread.title)
	state := threadState(response.Thread.Status)
	if turns := response.Thread.Turns; reconnecting && state == stateIdle && len(turns) != 0 {
		state = turnState(turns[len(turns)-1].Status)
	}
	m.setState(state)
	m.live.items = nil
	m.live.byID = nil
	m.restoreWorkspaceDraft()
}

func (m *model) replayResumed(response *resumedThread, held []notificationMsg) tea.Cmd {
	items := snapshotItems(response.Thread.Turns)
	m.out.loads++
	m.commit(threadKey(m.thread.id, m.out.loads), []string{m.threadSeparator()})
	if len(items) > maxSettledItems {
		m.commit(fmt.Sprintf("earlier:%s:%d", m.thread.id, m.out.loads), []string{rowGutter + pluralText(len(items)-maxSettledItems, "earlier item") + " not shown; the replay keeps the newest " + strconv.Itoa(maxSettledItems)})
		items = items[len(items)-maxSettledItems:]
	}
	m.settleResumedItems(items)
	m.restoreActiveTurn(response)
	command := m.replayHeld(held)
	m.emitStatus()
	return command
}

func snapshotItems(turns []rpc.Turn) []turnItem {
	var items []turnItem
	for _, turn := range turns {
		for _, item := range turn.Items {
			items = append(items, turnItem{turn: turn.ID, item: item})
		}
	}
	return items
}

func (m *model) settleResumedItems(items []turnItem) {
	var turn string
	for _, entry := range items {
		if entry.item.Type == "userMessage" {
			m.input.history.add(entry.item.Text, entry.turn)
		}
		if entry.turn != turn {
			m.flushGroup()
			turn = entry.turn
			m.thread.turnID = turn
		}
		if entry.item.Status == rpc.StatusInProgress {
			m.resumeLiveItem(entry.turn, entry.item)
			continue
		}
		if entry.item.Type == "agentMessage" {
			m.settleAnswer(entry.item)
			continue
		}
		m.settleItem(itemKey(m.thread.id, entry.turn, entry.item.ID), entry.item, nil)
	}
	m.flushGroup()
	m.thread.turnID = ""
	m.thread.turnEffort = nil
}

func (m *model) resumeLiveItem(turnID string, item rpc.Item) {
	live := m.liveItem(m.thread.id, turnID, item.ID)
	if live == nil {
		return
	}
	live.Item = mergeItem(sanitizeItem(item), live.Item)
}

func (m *model) restoreActiveTurn(response *resumedThread) {
	m.live.caughtUp = ""
	for _, turn := range response.Thread.Turns {
		if turn.Status != "inProgress" {
			m.markTurnEnded(turn.ID)
			continue
		}
		m.thread.turnID = turn.ID
		m.thread.turnEffort = response.turnEffort
		m.thread.turnEffortAuto = response.turnEffortAuto
		m.live.caughtUp = turn.ID
	}
	if m.thread.turnID == "" || m.turnEnded(m.live.planTurn) {
		m.live.plan = nil
	}
	if m.thread.turnID == "" {
		m.live.retryUntil = time.Time{}
		m.endTurnNotice()
	}
}

func (m *model) replayHeld(held []notificationMsg) tea.Cmd {
	var cmds []tea.Cmd
	for _, note := range held {
		command, err := m.applyDecodedNotification(note)
		if err != nil {
			m.protocolError(note.method, err)
			continue
		}
		cmds = append(cmds, command)
	}
	return tea.Sequence(cmds...)
}

func (m *model) applyNewThread(msg resultMsg) tea.Cmd {
	response, ok := msg.value.(*rpc.ThreadStartResponse)
	if !ok {
		return m.unexpectedResult("new thread")
	}
	m.resetPendingResume("")
	m.setThread(response.Thread.ID)
	m.conn.threadOpen = true
	m.thread.cwd = response.Cwd
	m.thread.approvalMode = approvalFromPolicy(response.ApprovalPolicy)
	m.thread.turnEffort = nil
	m.thread.effort = response.ReasoningEffort
	m.thread.modelName = response.Model
	m.thread.title = threadTitle(response.Thread)
	m.rememberThreadTitle(response.Thread.ID, m.thread.title)
	m.setThreadParent(response.Thread.ParentThreadID)
	m.noticeMoved(m.thread.title)
	requested := cmp.Or(msg.sandbox, m.conn.opts.Sandbox, "workspace-write")
	m.adoptSandbox(requested, response.Sandbox.Type, response.EffectiveSandbox, response.SandboxFallback)
	m.live.items = nil
	m.live.byID = nil
	m.setState(stateIdle)
	m.out.loads++
	m.commit(threadKey(m.thread.id, m.out.loads), []string{"started " + m.thread.title})
	m.restoreWorkspaceDraft()
	return tea.Batch(m.loadParentMeta(m.thread.parentID), m.refreshThreadMentions())
}

func (m *model) applyRecipeRun(msg resultMsg) tea.Cmd {
	result, ok := msg.value.(*rpc.RecipeRunResult)
	if !ok {
		return m.unexpectedResult("run")
	}
	target := sanitizeText(cmp.Or(result.Target, msg.text))
	status := sanitizeText(cmp.Or(result.Status, rpc.RecipeRunStatusStarted))
	if result.RunID != "" {
		m.noticef("run %s %s (%s)", target, status, sanitizeText(result.RunID))
		return nil
	}
	m.noticef("run %s %s", target, status)
	return nil
}

func (m *model) rememberThreadTitle(id, title string) {
	if id == "" || title == "" {
		return
	}
	if m.thread.titles == nil {
		m.thread.titles = make(map[string]string)
	}
	m.thread.titles[id] = title
	if id == m.thread.parentID {
		m.thread.parentTitle = title
	}
}

func (m *model) setThreadParent(parentID string) {
	id := sanitizeText(strings.TrimSpace(parentID))
	m.thread.parentID = id
	if id == "" {
		m.thread.parentTitle = ""
		return
	}
	m.thread.parentTitle = cmp.Or(m.thread.titles[id], id)
}

func (m *model) loadParentMeta(parentID string) tea.Cmd {
	if parentID == "" || m.conn.client == nil {
		return nil
	}
	if title := m.thread.titles[parentID]; title != "" && title != parentID {
		return nil
	}
	params := rpc.ThreadReadParams{ThreadID: parentID}
	return m.call("parentMeta", "thread/read", params, new(rpc.ThreadReadResponse), parentID)
}

func (m *model) applyParentMeta(msg resultMsg) {
	if msg.err != nil {
		return
	}
	result, ok := msg.value.(*rpc.ThreadReadResponse)
	if !ok || result.Thread.ID == "" {
		return
	}
	m.rememberThreadTitle(result.Thread.ID, threadTitle(result.Thread))
}

func (m *model) backToParent() tea.Cmd {
	if m.thread.parentID == "" {
		return nil
	}
	return m.resumeCommand(m.thread.parentID)
}

func threadKey(threadID string, load int) string {
	return fmt.Sprintf("thread:%s:%d", threadID, load)
}

func (m *model) threadSeparator() string {
	return m.screen.fit("── "+m.thread.title+" ──", terminalWidth(m.screen.width))
}

func serverSandbox(serverType, fallback string) string {
	switch serverType {
	case "dangerFullAccess":
		return "off"
	case "workspaceWrite":
		return "workspace-write"
	case "readOnly":
		return "read-only"
	default:
		return fallback
	}
}

func (m *model) applyForked(value any) tea.Cmd {
	response, ok := value.(*rpc.ThreadForkResponse)
	if !ok {
		return m.unexpectedResult("forked thread")
	}
	m.noticeMoved(threadTitle(response.Thread))
	return m.resumeThread(response.Thread.ID)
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
	notice := "Open " + url + " to sign in"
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

type shellParams struct {
	Command        []string `json:"command"`
	Cwd            string   `json:"cwd"`
	TimeoutMS      int64    `json:"timeoutMs"`
	OutputBytesCap int64    `json:"outputBytesCap"`
}

const (
	shellTimeoutMS = 120000
	shellOutputCap = 65536
	shellMargin    = 10 * time.Second
)

func (m *model) runShell() tea.Cmd {
	command := m.input.composer.shellLine()
	if textinput.Blank(command) {
		return nil
	}
	if m.machineOffline() {
		return nil
	}
	if m.conn.link.Endpoint != "" && m.thread.id != "" && !m.threadReady() {
		return nil
	}
	excluded := m.input.shellExcluded
	m.input.composer.keepShellChips()
	m.input.shells++
	return m.shellCommand(m.input.shells, command, excluded)
}

func (c editor) shellLine() string {
	return c.joined(0, len(c.text), func(ch chip) string {
		if ch.shell {
			return ""
		}
		return ch.text
	})
}

func (c *editor) keepShellChips() {
	kept := slices.DeleteFunc(c.chips, func(ch chip) bool { return !ch.shell })
	c.SetValue("")
	c.chips, c.lead = kept, len(kept)
	c.prune()
}

func (m *model) shellCommand(n int, command string, excluded bool) tea.Cmd {
	argv := []string{"sh", "-c", command}
	if m.conn.platformFamily == "windows" {
		argv = []string{"cmd", "/C", command}
	}
	params := shellParams{Command: argv, Cwd: m.workDir(), TimeoutMS: shellTimeoutMS, OutputBytesCap: shellOutputCap}
	client, done, clock := m.conn.client, m.conn.done, m.conn.clock
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			return shellResultMsg{n: n, command: command, excluded: excluded, err: errors.New("rpc client is not connected")}
		}
		ctx, cancel := boundedContext(done, shellTimeoutMS*time.Millisecond+shellMargin)
		defer cancel()
		started := clock()
		var result rpc.CommandExecResponse
		err := client.Call(ctx, "command/exec", params, &result)
		return shellResultMsg{n: n, command: command, excluded: excluded, result: result, err: err, elapsed: clock().Sub(started)}
	})
}

func (m *model) applyShell(msg shellResultMsg) {
	key := "shell:" + strconv.Itoa(msg.n)
	ms := msg.elapsed.Milliseconds()
	command := textinput.DisplayLine(msg.command)
	rowMark := "!"
	if msg.excluded {
		rowMark = "!!"
	}
	detail := textLines(sanitizeText(textinput.DisplayBlock(msg.command)))
	if msg.err != nil {
		r := row{label: rowMark, subject: command, state: "Failed", duration: durationText(&ms), body: textLines(sanitizeText(msg.err.Error())), dimBody: true}
		full := r
		full.detail = detail
		m.commitFull(key, m.renderRow(r), m.renderRow(full))
		return
	}
	output := shellOutput(msg.result)
	exit := msg.result.ExitCode
	status := "completed"
	if exit != 0 {
		status = "failed"
	} else {
		m.thread.candyFails = 0
	}
	item := rpc.Item{Type: "commandExecution", Command: command, Status: status, Output: output, ExitCode: &exit, DurationMs: &ms}
	r := m.commandRow(item, m.screen.level())
	r.mark, r.label = "", rowMark
	full := m.commandRow(item, verbosityFull)
	full.mark, full.label, full.detail = "", rowMark, detail
	m.commitFull(key, m.renderRow(r), m.renderRow(full))
	if msg.excluded || !m.draftHoldsOnlyShellOutput() {
		return
	}
	label := fmt.Sprintf("[Shell #%d exit %d, %s]", msg.n, exit, pluralText(len(textLines(output)), "line"))
	m.input.composer.addChip(chip{label: label, text: shellExpansion(command, exit, output), shell: true})
}

func (m *model) draftHoldsOnlyShellOutput() bool {
	composer := &m.input.composer
	if len(composer.text) > 0 {
		return false
	}
	return !slices.ContainsFunc(composer.chips, func(ch chip) bool { return !ch.shell })
}

func shellOutput(result rpc.CommandExecResponse) string {
	var parts []string
	for _, text := range []string{result.Stdout, result.Stderr} {
		if text != "" {
			parts = append(parts, strings.TrimSuffix(text, "\n"))
		}
	}
	return sanitizeText(strings.Join(parts, "\n"))
}

func shellExpansion(command string, exit int, output string) string {
	fence := strings.Repeat("`", max(3, longestBacktickRun(output)+1))
	span := "`"
	if strings.Contains(command, "`") {
		span, command = "``", " "+command+" "
	}
	return fmt.Sprintf("Output of %s%s%s (exit %d):\n%s\n%s\n%s", span, command, span, exit, fence, output, fence)
}

func longestBacktickRun(text string) int {
	longest, run := 0, 0
	for _, r := range text {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}
