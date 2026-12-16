package tui

import (
	"cmp"
	"encoding/json/v2"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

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
