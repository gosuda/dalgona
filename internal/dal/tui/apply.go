package tui

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

func (m *model) applyNotification(msg notificationMsg) tea.Cmd {
	if m.holdPendingResume(msg) {
		return nil
	}
	command, err := m.applyDecodedNotification(msg)
	if err != nil {
		m.protocolError(msg.method, err)
		return nil
	}
	m.emitStatus()
	return command
}

func (m *model) holdPendingResume(msg notificationMsg) bool {
	p := m.pending
	if p == nil || p.target == "" || msg.threadID != p.target {
		return false
	}
	if p.failed {
		return true
	}
	if len(p.held) >= pendingResumeLimit {
		p.failed = true
		p.held = nil
		m.errorf("Resume failed: more than %d live notifications arrived before the snapshot for %s. Run /resume again.", pendingResumeLimit, p.target)
		return true
	}
	p.held = append(p.held, msg)
	return true
}

func (m *model) pendingState() *pendingResume {
	if m.pending == nil {
		m.pending = &pendingResume{}
	}
	return m.pending
}

func (m *model) resetPendingResume(target string) int {
	p := m.pendingState()
	p.seq++
	p.target, p.held, p.failed = target, nil, false
	return p.seq
}

func (m *model) clearPendingResume() {
	if m.pending == nil {
		return
	}
	m.pending.target, m.pending.held, m.pending.failed = "", nil, false
}

func (m *model) concludePendingResume(seq int) bool {
	p := m.pending
	if p == nil || seq == 0 {
		return false
	}
	if seq != p.seq {
		return true
	}
	m.clearPendingResume()
	return false
}

func (m *model) applyDecodedNotification(msg notificationMsg) (tea.Cmd, error) {
	switch msg.method {
	case "thread/started", "thread/status/changed", "thread/name/updated", "thread/reverted", "thread/tokenUsage/updated", "serverRequest/resolved":
		return nil, m.applyThreadNotification(msg)
	case "turn/started", "turn/completed", "turn/plan/updated", "dalgona/retry/wait":
		return m.applyTurnNotification(msg)
	case "item/started", "item/completed", "item/agentMessage/delta", "item/reasoning/textDelta", "item/commandExecution/outputDelta", "item/fileChange/patchUpdated":
		return m.applyItemNotification(msg)
	default:
		return m.applyEventNotification(msg)
	}
}

func (m *model) applyEventNotification(msg notificationMsg) (tea.Cmd, error) {
	switch msg.method {
	case "error":
		return nil, m.applyError(msg.params)
	case "dalgona/thread/childSpawned":
		return nil, m.applyChildSpawned(msg.params)
	case "dalgona/advisor/note", "dalgona/tool/judged", "dalgona/turn/judged", "dalgona/turn/effort":
		return nil, m.applyDalgonaNotification(msg)
	case rpc.MethodTopologyUpdated:
		return m.applyTopologyNotification(msg.params)
	case rpc.MethodAuthCompleted:
		return m.applyLoginCompleted(msg.params)
	case "warning":
		return nil, m.applyAnswerWarning(msg.params)
	default:
		return nil, nil
	}
}

func (m *model) applyDalgonaNotification(msg notificationMsg) error {
	switch msg.method {
	case "dalgona/advisor/note":
		return m.applyAdvisorNote(msg.params)
	case "dalgona/tool/judged":
		return m.applyToolJudged(msg.params)
	case "dalgona/turn/judged":
		return m.applyTurnJudged(msg.params)
	case "dalgona/turn/effort":
		return m.applyTurnEffort(msg.params)
	}
	return nil
}

func (m *model) applyThreadNotification(msg notificationMsg) error {
	switch msg.method {
	case "serverRequest/resolved":
		return m.applyRequestResolved(msg.params)
	case "thread/started":
		return m.applyThreadStarted(msg.params)
	case "thread/status/changed":
		return m.applyThreadStatus(msg.params)
	case "thread/tokenUsage/updated":
		return m.applyTokenUsage(msg.params)
	case "thread/name/updated":
		return m.applyThreadName(msg.params)
	default:
		m.noticef("files changed by later turns are not reverted")
		return nil
	}
}

func (m *model) applyTurnNotification(msg notificationMsg) (tea.Cmd, error) {
	switch msg.method {
	case "turn/started":
		return nil, m.applyTurnStarted(msg.params)
	case "turn/completed":
		return m.applyTurnCompleted(msg.params)
	case "dalgona/retry/wait":
		return nil, m.applyRetryWait(msg.params)
	default:
		return nil, m.applyPlan(msg.params)
	}
}

func (m *model) applyItemNotification(msg notificationMsg) (tea.Cmd, error) {
	switch msg.method {
	case "item/fileChange/patchUpdated":
		return nil, m.applyPatchUpdated(msg.params)
	case "item/started":
		return m.applyItemStarted(msg.params)
	case "item/completed":
		return nil, m.applyItemCompleted(msg.completed)
	default:
		return nil, m.applyDelta(msg.method, msg.params)
	}
}

func (m *model) applyThreadStarted(params jsontext.Value) error {
	event, err := decodeParams[rpc.ThreadStartedNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptThread(event.Thread.ID) {
		return nil
	}
	m.thread.title = threadTitle(event.Thread)
	m.rememberThreadTitle(event.Thread.ID, m.thread.title)
	m.setThreadParent(event.Thread.ParentThreadID)
	m.applyThreadActivity(event.Thread.Status)
	return nil
}

func (m *model) applyThreadStatus(params jsontext.Value) error {
	event, err := decodeParams[rpc.ThreadStatusChangedNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptThread(event.ThreadID) || event.Seq < m.thread.seq {
		return nil
	}
	m.thread.seq = max(m.thread.seq, event.Seq)
	m.applyThreadActivity(event.Status)
	return nil
}

func (m *model) applyThreadActivity(status rpc.ThreadStatus) {
	state := threadState(status)
	switch {
	case state == stateIdle:
		m.applyIdleStatus()
	case state == stateUnknown && m.turnActiveState():
		return
	default:
		m.setState(state)
	}
}

func (m *model) applyIdleStatus() {
	if m.thread.interruptPending || m.thread.turnSent && m.thread.turnID == "" {
		return
	}
	if m.noticeRetry {
		m.noticef("")
	}
	if endedTurnState(m.thread.state) {
		m.clearActiveTimers()
		return
	}
	if m.thread.turnID != "" {
		m.thread.lastTurnStatus = stateUnknown
	}
	m.setState(stateIdle)
}

func (m *model) applyThreadName(params jsontext.Value) error {
	event, err := decodeParams[rpc.ThreadNameUpdatedNotification](params)
	if err != nil {
		return err
	}
	name := sanitizeText(cmp.Or(event.ThreadName, event.ThreadID))
	m.rememberThreadTitle(event.ThreadID, name)
	if m.acceptThread(event.ThreadID) {
		m.thread.title = name
	}
	return nil
}

func (m *model) applyChildSpawned(params jsontext.Value) error {
	event, err := decodeParams[rpc.ChildSpawnedNotification](params)
	if err != nil {
		return err
	}
	if m.acceptThread(event.ThreadID) {
		m.attachChild(sanitizeText(event.ChildID))
		if m.conn.opts.OnChildSpawned != nil {
			m.conn.opts.OnChildSpawned(event.ChildID, event.Cwd)
		}
	}
	return nil
}

func (m *model) applyAdvisorNote(params jsontext.Value) error {
	event, err := decodeParams[rpc.AdvisorNoteNotification](params)
	if err != nil {
		return err
	}
	if m.acceptThread(event.ThreadID) {
		m.out.seq++
		key := fmt.Sprintf("advisor:%s:%d", event.ThreadID, m.out.seq)
		m.guardCommit(key, m.renderAdvisorCard(event.Advisor, event.Severity, event.Note))
	}
	return nil
}

type judgedReport struct {
	threadID    string
	turnID      string
	targetID    string
	verdict     string
	summary     string
	paths       []string
	attribution reviewAttribution
}

func (m *model) applyJudged(r judgedReport) {
	if !m.acceptThread(r.threadID) {
		return
	}
	key := "review:" + r.threadID + ":" + r.turnID
	if r.targetID != "" {
		key += ":" + r.targetID
	}
	if r.verdict == "error" || r.verdict == "flagged" {
		m.thread.turnFailed = true
	}
	m.printReview(key, r.verdict, r.summary, r.paths, r.attribution)
}

func (m *model) applyToolJudged(params jsontext.Value) error {
	e, err := decodeParams[rpc.ToolJudgedNotification](params)
	if err != nil {
		return err
	}
	m.applyJudged(judgedReport{e.ThreadID, e.TurnID, e.ItemID, e.Verdict, e.Summary, e.Paths, reviewAttribution{e.By, e.Fallback, e.Judges}})
	return nil
}

func (m *model) applyTurnJudged(params jsontext.Value) error {
	e, err := decodeParams[rpc.TurnJudgedNotification](params)
	if err != nil {
		return err
	}
	m.applyJudged(judgedReport{e.ThreadID, e.TurnID, "", e.Verdict, e.Summary, e.Paths, reviewAttribution{e.By, e.Fallback, e.Judges}})
	return nil
}

func (m *model) applyLoginCompleted(params jsontext.Value) (tea.Cmd, error) {
	event, err := decodeParams[rpc.AuthCompletedNotification](params)
	if err != nil {
		return nil, err
	}
	if m.foreignAuthEvent(event.TransactionID) {
		return nil, nil
	}
	if event.Success {
		if m.conn.startup == startupSignIn {
			m.conn.startup = startupModel
		}
		m.closeLogin()
		if m.deciderLogin != "" && event.Provider == m.deciderLogin {
			m.noticef("Signed in to %s. Open /preset, select Decider and choose %s", event.Provider, event.Provider)
		} else {
			m.signedIn(cmp.Or(event.Provider, event.Target.ID))
		}
		m.deciderLogin = ""
		return m.loadLevels(), nil
	}
	m.applyLoginFailure(event)
	return nil, nil
}

func (m *model) foreignAuthEvent(transactionID string) bool {
	return m.login != nil && m.login.txID != "" && transactionID != "" && transactionID != m.login.txID
}

func (m *model) applyLoginFailure(event rpc.AuthCompletedNotification) {
	if m.login != nil && m.login.phase == loginAPIKey {
		m.login.txID, m.login.submitting = "", false
		m.login.err = sanitizeText(cmp.Or(event.Error, "unknown error"))
		return
	}
	m.closeWaitingLogin()
	if event.State != rpc.AuthStateCancelled {
		m.loginFailed(cmp.Or(event.Error, "unknown error"))
	}
}

func (m *model) applyTurnEffort(params jsontext.Value) error {
	e, err := decodeParams[rpc.TurnEffortNotification](params)
	if err != nil {
		return err
	}
	if e.ThreadID == m.thread.id && m.thread.turnID != "" && e.TurnID == m.thread.turnID {
		m.thread.turnEffort = &e.Effort
		m.thread.turnEffortAuto = e.Auto
		m.thread.turnRevision++
	}
	return nil
}

func (m *model) acceptTurnBoundary(threadID, turnID string) (bool, error) {
	if !m.acceptThread(threadID) || m.turnEnded(turnID) {
		return false, nil
	}
	if turnID == "" {
		return false, fmt.Errorf("missing turn ID")
	}
	return true, nil
}

func (m *model) applyTurnStarted(params jsontext.Value) error {
	event, err := decodeParams[rpc.TurnStartedNotification](params)
	if err != nil {
		return err
	}
	if accepted, err := m.acceptTurnBoundary(event.ThreadID, event.Turn.ID); err != nil || !accepted {
		return err
	}
	continuing := m.thread.turnSent || event.Turn.ID == m.thread.turnID
	m.trackTurn(event.ThreadID, event.Turn.ID)
	m.thread.turnEffort = nil
	m.thread.turnRevision++
	if !continuing || m.thread.turnStartedAt.IsZero() {
		m.thread.turnStartedAt = m.now()
	}
	m.thread.turnSent = false
	m.resetCandyTurn()
	if !continuing || m.notice != interruptNotice {
		m.noticef("")
	}
	m.setState(stateRunning)
	return nil
}

func (m *model) resetCandyTurn() {
	m.thread.turnHasVerify = false
	m.thread.turnFailed = false
	if m.thread.candy == candyStampedClean {
		m.thread.candy = candyIntact
	}
}

func (m *model) trackTurn(threadID, turnID string) {
	if m.thread.turnID == turnID {
		return
	}
	if m.thread.turnID != "" {
		m.closeTurn(threadID, m.thread.turnID)
	}
	m.thread.turnID = turnID
	m.thread.turnRevision++
}

func (m *model) endTurnNotice() {
	if m.noticeRetry || m.notice == interruptNotice {
		m.noticef("")
	}
}

func (m *model) closeTurn(threadID, turnID string) {
	m.endLiveItems(threadID)
	m.markTurnEnded(turnID)
	m.live.plan = nil
	m.live.retryUntil = time.Time{}
	m.clearSubagentDock()
}

func (m *model) markTurnEnded(turnID string) {
	if turnID == "" || m.turnEnded(turnID) {
		return
	}
	if m.thread.completedTurns == nil {
		m.thread.completedTurns = map[string]struct{}{}
	}
	m.thread.completedTurns[turnID] = struct{}{}
	m.thread.turnRevision++
}

func (m *model) turnEnded(turnID string) bool {
	_, ended := m.thread.completedTurns[turnID]
	return ended
}

func (m *model) otherTurn(turnID string) bool {
	return turnID != "" && (m.turnEnded(turnID) || m.thread.turnID != "" && turnID != m.thread.turnID)
}

func (m *model) applyTurnCompleted(params jsontext.Value) (tea.Cmd, error) {
	event, err := decodeParams[rpc.TurnCompletedNotification](params)
	if err != nil {
		return nil, err
	}
	if accepted, err := m.acceptTurnBoundary(event.ThreadID, event.Turn.ID); err != nil || !accepted {
		return nil, err
	}
	if m.thread.turnID != "" && event.Turn.ID != m.thread.turnID {
		m.markTurnEnded(event.Turn.ID)
		return nil, nil
	}
	m.closeTurn(event.ThreadID, event.Turn.ID)
	m.thread.turnID = ""
	m.thread.turnEffort = nil
	m.thread.turnRevision++
	m.thread.lastTurnStatus = turnState(event.Turn.Status)
	m.recordCandyTurnEnd(event.Turn.ID, event.Turn.Status)
	m.setState(m.thread.lastTurnStatus)
	notify := m.notify(m.notifyLine(m.displayStateWord()))
	if m.thread.state == stateInterrupted {
		m.noticef("")
	}
	m.endTurnNotice()
	return m.turnDoneCmd(notify), nil
}

func (m *model) endLiveItems(threadID string) {
	m.live.asks = nil
	m.finishAnswers(threadID)
	m.live.items = slices.DeleteFunc(m.live.items, func(item liveItem) bool { return !isAdvisorItem(item.Item) })
	m.rebuildLiveIndex()
}

func (m *model) finishAnswers(threadID string) {
	for i := range m.live.items {
		if item := &m.live.items[i]; item.Type == "agentMessage" {
			m.finishAnswer(threadID, item, string(item.text))
		}
	}
}

func (m *model) settleReasoning(threadID, turnID string) {
	var settled []liveItem
	m.live.items = slices.DeleteFunc(m.live.items, func(item liveItem) bool {
		if item.Type != "reasoning" {
			return false
		}
		settled = append(settled, item)
		return true
	})
	if len(settled) == 0 {
		return
	}
	m.rebuildLiveIndex()
	for _, item := range settled {
		key := itemKey(threadID, cmp.Or(item.turnID, turnID), item.ID)
		m.settleItem(key, item.snapshot(), nil)
		m.out.printed[key] = struct{}{}
	}
}

func (m *model) recordCandyTurnEnd(turnID, status string) {
	hasVerify, failed := m.thread.turnHasVerify, m.thread.turnFailed
	m.thread.turnHasVerify = false
	m.thread.turnFailed = false
	if turnID != "" {
		if m.thread.candyLastTurn == turnID {
			return
		}
		m.thread.candyLastTurn = turnID
	}
	switch {
	case status == "failed" || failed:
		m.thread.candyFails++
		m.thread.candy = candyIntact
	case status == rpc.StatusCompleted && hasVerify:
		m.thread.candyFails = 0
		m.thread.candy = candyStampedClean
	}
}

func (m *model) recordCandyItem(item rpc.Item) {
	switch item.Type {
	case "commandExecution":
		m.thread.turnHasVerify = true
		if item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0) {
			m.thread.turnFailed = true
		}
	case "contextCompaction":
		m.thread.candyFails = 0
		m.thread.candy = candyIntact
		m.thread.compacted = true
	}
}

func (m *model) turnDoneCmd(notify tea.Cmd) tea.Cmd {
	if m.thread.state != stateIdle {
		if len(m.queue) > 0 {
			separator := m.iconSet().separator
			m.noticef("Held%s%d%sEnter on an empty prompt sends the next", separator, len(m.queue), separator)
		}
		return notify
	}
	return tea.Batch(notify, m.startQueuedFollowup())
}

func (m *model) applyItemStarted(params jsontext.Value) (tea.Cmd, error) {
	event, err := decodeParams[rpc.ItemStartedNotification](params)
	if err != nil {
		return nil, err
	}
	if !m.acceptTurnEvent(event.ThreadID, event.TurnID) {
		return nil, nil
	}
	live := m.liveItem(event.ThreadID, event.TurnID, event.Item.ID)
	if live == nil {
		return nil, nil
	}
	live.start(event.Item)
	m.refreshToolReview(live)
	return m.syncSubagentItem(live.Item, false), nil
}

func (m *model) applyItemCompleted(completed *itemCompletion) error {
	if completed.err != nil {
		return completed.err
	}
	event := completed.event
	m.forgetPatch(patchKey{event.ThreadID, event.Item.ID})
	if !m.acceptTurnEvent(event.ThreadID, event.TurnID) {
		return nil
	}
	live := m.liveItem(event.ThreadID, event.TurnID, event.Item.ID)
	if live == nil {
		return nil
	}
	final := completed.final
	if final.Type == "userMessage" {
		m.input.history.add(event.Item.Text, m.thread.turnID)
	}
	answer := cmp.Or(final.Type, live.Type) == "agentMessage"
	if answer {
		m.finishAnswer(event.ThreadID, live, final.Text)
	}
	children := live.children
	item := live.settle(final)
	m.recordCandyItem(item)
	m.syncSubagentItem(item, true)
	m.live.items = slices.DeleteFunc(m.live.items, func(candidate liveItem) bool { return candidate.ID == item.ID })
	m.rebuildLiveIndex()
	key := itemKey(event.ThreadID, event.TurnID, item.ID)
	if !answer && !isAdvisorItem(item) {
		m.settleItem(key, item, children)
	}
	m.out.printed[key] = struct{}{}
	return nil
}

func (m *model) liveItem(threadID, turnID, id string) *liveItem {
	if m.live.byID == nil {
		m.rebuildLiveIndex()
	}
	if index, ok := m.live.byID[id]; ok {
		item := &m.live.items[index]
		item.turnID = cmp.Or(item.turnID, turnID)
		return item
	}
	if _, settled := m.out.printed[itemKey(threadID, turnID, id)]; settled {
		return nil
	}
	item := liveItem{
		turnID: turnID,
		ID:     id,
	}
	m.live.items = append(m.live.items, item)
	m.live.byID[id] = len(m.live.items) - 1
	return &m.live.items[len(m.live.items)-1]
}

func (m *model) rebuildLiveIndex() {
	m.live.byID = make(map[string]int, len(m.live.items))
	for i := range m.live.items {
		m.live.byID[m.live.items[i].ID] = i
	}
}

func mergeItem(item, live rpc.Item) rpc.Item {
	item.Text = cmp.Or(item.Text, live.Text)
	item.Output = cmp.Or(item.Output, live.Output)
	item.Command = cmp.Or(item.Command, live.Command)
	item.Cwd = cmp.Or(item.Cwd, live.Cwd)
	item.Tool = cmp.Or(item.Tool, live.Tool)
	item.Server = cmp.Or(item.Server, live.Server)
	item.Type = cmp.Or(item.Type, live.Type)
	if (item.Type == rpc.KindDynamic || item.Type == rpc.KindMCP) &&
		item.Tool == live.Tool && len(item.Arguments) == 0 && !isAskItem(item) {
		item.Arguments = live.Arguments
	}
	return item
}

func (m *model) applyDelta(method string, params jsontext.Value) error {
	delta := m.live.deltas
	if err := delta.decode(params); err != nil {
		return err
	}
	if !m.acceptTurnEvent(delta.threadID, delta.turnID) {
		return nil
	}
	kind := deltaType(method)
	if kind == "agentMessage" {
		m.settleReasoning(delta.threadID, cmp.Or(delta.turnID, m.thread.turnID))
	}
	item := m.deltaItem(delta.threadID, delta.turnID, delta.itemID)
	if item == nil {
		return nil
	}
	item.Type = kind
	if item.Type == "agentMessage" {
		m.streamAnswer(delta.threadID, item, delta.text)
		return nil
	}
	if item.Type == rpc.KindCommand {
		item.streamCommand(delta.text)
		m.refreshToolReview(item)
	} else {
		item.text = appendSanitized(item.text, delta.text)
	}
	return nil
}

func (m *model) deltaItem(threadID, turnID, id string) *liveItem {
	if m.live.byID == nil {
		m.rebuildLiveIndex()
	}
	_, known := m.live.byID[id]
	item := m.liveItem(threadID, turnID, id)
	if item != nil && !known && m.live.caughtUp != "" && cmp.Or(turnID, m.thread.turnID) == m.live.caughtUp {
		item.gapped = true
	}
	return item
}

func deltaType(method string) string {
	switch method {
	case "item/commandExecution/outputDelta":
		return "commandExecution"
	case "item/reasoning/textDelta":
		return "reasoning"
	default:
		return "agentMessage"
	}
}

func (m *model) applyPlan(params jsontext.Value) error {
	event, err := decodeParams[rpc.TurnPlanUpdatedNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptThread(event.ThreadID) || m.turnEnded(event.TurnID) {
		return nil
	}
	if event.TurnID != m.live.planTurn {
		m.live.planTurn = event.TurnID
		m.live.planN = 0
	}
	m.live.plan = event.Plan
	m.commitFull(fmt.Sprintf("plan:%s:%d", event.TurnID, m.live.planN), guardCommitLines(m.planLines(event.Plan, m.screen.level())), guardCommitLines(m.planLines(event.Plan, verbosityFull)))
	m.live.planN++
	return nil
}

func (m *model) applyRetryWait(params jsontext.Value) error {
	event, err := decodeParams[rpc.RetryWaitNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptTurnEvent(event.ThreadID, event.TurnID) || !m.turnActiveState() {
		return nil
	}
	m.live.retryUntil = time.Time{}
	if event.RemainingMS > 0 {
		m.live.retryUntil = m.now().Add(time.Duration(event.RemainingMS) * time.Millisecond)
	}
	return nil
}

func planStatus(status string) string {
	switch status {
	case "completed", "inProgress":
		return uilanguage.Status(status).Label().Word
	}
	return "Pending"
}

const planVisibleSteps = 5

func (m *model) planLines(plan []rpc.TurnPlanStep, level string) []string {
	lines := []string{rowGutter + m.screen.theme.paintBold(roleText, "Plan")}
	for i, step := range plan {
		if i == planVisibleSteps && level != verbosityFull {
			lines = append(lines, m.bodyRows([]string{m.dimText(fmt.Sprintf("+%d more", len(plan)-planVisibleSteps))}, false)...)
			break
		}
		text := textLines(sanitizeText(step.Step))
		if level != verbosityFull {
			text = text[:min(1, len(text))]
		}
		lines = append(lines, m.stateRows(planStatus(step.Status), text)...)
	}
	return append(lines, "")
}

func (m *model) applyError(params jsontext.Value) error {
	event, err := decodeParams[rpc.ErrorNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptThread(event.ThreadID) || m.turnEnded(event.TurnID) {
		return nil
	}
	if event.WillRetry {
		m.noticef("error: %s; retrying the turn, no action needed", event.Error.Message)
		m.noticeRetry = true
		return nil
	}
	m.endTurnNotice()
	m.endLiveItems(event.ThreadID)
	m.live.plan = nil
	m.recordCandyTurnEnd(cmp.Or(event.TurnID, m.thread.turnID), "failed")
	m.setState(stateFailed)
	m.errorf("error: %s; retry the turn, %s, or /new", event.Error.Message, m.resumeHint())
	return nil
}

func (m *model) acceptThread(id string) bool {
	if m.thread.id == "" {
		m.setThread(id)
	}
	return id == m.thread.id
}

func (m *model) acceptTurnEvent(threadID, turnID string) bool {
	return m.acceptThread(threadID) && !m.otherTurn(turnID)
}

func (m *model) setThread(id string) {
	if id == m.thread.id {
		return
	}
	m.thread.id = id
	m.thread.parentID = ""
	m.thread.parentTitle = ""
	m.thread.turnID = ""
	m.thread.turnEffort = nil
	m.thread.turnRevision++
	m.thread.seq = 0
	m.thread.completedTurns = nil
	m.thread.lastTurnStatus = ""
	m.clearActiveTimers()
	m.live.plan = nil
	m.live.resolved = nil
	m.live.asks = nil
	m.live.caughtUp = ""
	m.live.topology = nil
	m.live.agentsTab = agentsTabCards
	m.clearSubagentDock()
	m.forgetUnshownPatches()
	m.thread.effort = ""
	m.thread.usage = rpc.ThreadTokenUsage{}
	m.thread.candy = candyIntact
	m.thread.candyFails = 0
	m.thread.candyLastTurn = ""
	m.thread.turnHasVerify = false
	m.thread.turnFailed = false
	m.thread.compacted = false
	m.setState(stateIdle)
	m.noticeRetry = false
	m.clearHint()
}

func (m *model) applyTokenUsage(params jsontext.Value) error {
	event, err := decodeParams[rpc.ThreadTokenUsageUpdatedNotification](params)
	if err != nil {
		return err
	}
	if !m.acceptThread(event.ThreadID) {
		return nil
	}
	m.thread.usage = event.TokenUsage
	m.thread.compacted = false
	return nil
}

func (m *model) noticeMoved(title string) {
	if n := len(m.queue); n > 0 {
		m.noticef("%d follow-ups moved to %s; press Enter on an empty prompt to send the next", n, title)
	}
}

func (m *model) protocolError(method string, err error) {
	m.errorf("protocol error in %s: %s; reconnect with %s or use /new", method, failureCause(err), m.resumeHint())
}

func (m *model) loginFailed(cause string) {
	m.errorf("Login failed: %s. Run /login again.", cause)
}

func (m *model) resumeHint() string {
	if m.thread.id == "" {
		return "/resume"
	}
	return "/resume " + m.thread.id
}

func threadTitle(thread rpc.Thread) string {
	if thread.Name == "" {
		return sanitizeText(thread.ID)
	}
	return sanitizeText(thread.Name)
}

func endedTurnState(state string) bool {
	return state == stateInterrupted || state == stateFailed
}

func threadState(status rpc.ThreadStatus) string {
	switch status.Type {
	case "active":
		if slices.Contains(status.ActiveFlags, "waitingOnApproval") {
			return stateAwaitingApproval
		}
		if slices.Contains(status.ActiveFlags, "waitingOnUserInput") {
			return stateAwaitingInput
		}
		return stateRunning
	case "systemError":
		return stateFailed
	case "idle", "notLoaded":
		return stateIdle
	default:
		return stateUnknown
	}
}

func turnState(status string) string {
	switch status {
	case rpc.StatusCompleted:
		return stateIdle
	case "interrupted":
		return stateInterrupted
	case rpc.StatusFailed:
		return stateFailed
	default:
		return stateUnknown
	}
}

func (m *model) setState(state string) {
	if m.thread.state != stateDisconnected {
		switch {
		case state == stateRunning && !m.turnActiveState():
			m.thread.lastTurnStatus = ""
		case state == stateIdle && m.thread.lastTurnStatus == stateUnknown:
			state = stateUnknown
		}
		m.thread.state = state
	}
	if !m.turnActiveState() {
		m.clearActiveTimers()
	}
	m.emitStatus()
}

func (m *model) emitStatus() {
	if m.conn.opts.OnStatus != nil && (m.conn.link.Endpoint == "" || m.conn.foreground) {
		m.conn.opts.OnStatus(Status{Endpoint: m.conn.link.Endpoint, Remote: m.conn.remote, State: m.thread.state, Seq: m.thread.seq, ThreadID: m.thread.id})
	}
}
