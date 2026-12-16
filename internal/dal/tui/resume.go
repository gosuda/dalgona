package tui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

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
	items, turnStatus := snapshotItems(response.Thread.Turns)
	m.adoptResumed(response, turnStatus)
	cmd := m.replayResumed(response, held, items)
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

func (m *model) adoptResumed(response *resumedThread, turnStatus string) {
	m.conn.startup = startupNone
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
	m.thread.lastTurnStatus = turnStatus
	switch {
	case (state == stateIdle || state == stateUnknown) && m.thread.lastTurnStatus == stateRunning:
		state = stateRunning
	case reconnecting && state == stateIdle && m.thread.lastTurnStatus != "":
		state = m.thread.lastTurnStatus
	}
	m.setState(state)
	m.live.items = nil
	m.live.byID = nil
	m.restoreWorkspaceDraft()
}

func (m *model) replayResumed(response *resumedThread, held []notificationMsg, items []turnItem) tea.Cmd {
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

func snapshotItems(turns []rpc.Turn) ([]turnItem, string) {
	var items []turnItem
	var status string
	for _, turn := range turns {
		if turn.Status == rpc.StatusInProgress {
			status = stateRunning
		}
		for _, item := range turn.Items {
			items = append(items, turnItem{turn: turn.ID, item: item})
		}
	}
	if status == "" && len(turns) != 0 {
		status = turnState(turns[len(turns)-1].Status)
	}
	return items, status
}

func (m *model) settleResumedItems(items []turnItem) {
	for _, entry := range items {
		if entry.item.Type == "userMessage" {
			m.input.history.add(entry.item.Text, entry.turn)
		}
		m.thread.turnID = entry.turn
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
	m.thread.turnID = ""
	m.thread.turnEffort = nil
}

func (m *model) resumeLiveItem(turnID string, item rpc.Item) {
	live := m.liveItem(m.thread.id, turnID, item.ID)
	if live == nil {
		return
	}
	live.start(item)
	live.gapped = item.Type == rpc.KindCommand && item.Output == ""
}

func (m *model) restoreActiveTurn(response *resumedThread) {
	m.live.caughtUp = ""
	for _, turn := range response.Thread.Turns {
		if turn.Status != rpc.StatusInProgress {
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
	m.conn.startup = startupNone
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
	rule := strings.Repeat(m.iconSet().rule, 2)
	return m.screen.fit(rule+" "+m.thread.title+" "+rule, terminalWidth(m.screen.width))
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
