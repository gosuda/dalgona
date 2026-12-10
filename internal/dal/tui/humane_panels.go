package tui

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	confirmUndoFiles   = "undo-files"
	methodMCPHealth    = "dalgona/mcp/health"
	methodMCPToggle    = "dalgona/mcp/toggle"
	methodMCPReconnect = "dalgona/mcp/reconnect"
)

type (
	mcpHealthParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name,omitzero"`
		Probe    bool   `json:"probe,omitzero"`
	}
	mcpHealthRow struct {
		Name          string `json:"name"`
		Source        string `json:"source"`
		Enabled       bool   `json:"enabled"`
		Editable      bool   `json:"editable"`
		Healthy       bool   `json:"healthy"`
		RuntimeStatus string `json:"runtimeStatus"`
		AuthStatus    string `json:"authStatus"`
		ToolCount     int    `json:"toolCount"`
		Error         string `json:"error,omitzero"`
		LatencyMs     int64  `json:"latencyMs,omitzero"`
	}
	mcpHealthResult struct {
		Version string         `json:"version"`
		Servers []mcpHealthRow `json:"servers"`
	}
	mcpToggleParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
	}
	mcpToggleResult struct {
		Name            string `json:"name"`
		Enabled         bool   `json:"enabled"`
		Version         string `json:"version"`
		RuntimeStatus   string `json:"runtimeStatus"`
		RestartRequired bool   `json:"restartRequired"`
	}
	mcpReconnectParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name,omitzero"`
	}
	mcpReconnectResult struct {
		Version         string         `json:"version"`
		Reconnected     []string       `json:"reconnected"`
		RestartRequired []string       `json:"restartRequired"`
		Servers         []mcpHealthRow `json:"servers"`
	}
)

func (m *model) btwCommand(argument string) tea.Cmd {
	question := strings.TrimSpace(argument)
	seq := m.nextInfoSeq()
	panel := &infoPanel{
		kind:        infoBtw,
		title:       "Side question (/btw)",
		cursor:      -1,
		seq:         seq,
		inputActive: question == "",
		inputLabel:  "btw: ",
		actions:     []string{"Enter ask · Esc close"},
		body:        []string{m.screen.dockTheme().paint(roleDim, "Zero-journal side question. Transcript and history stay untouched.")},
	}
	m.openInfo(panel)
	if question != "" {
		return m.sendBtwQuestion(question)
	}
	return nil
}

func (m *model) sendBtwQuestion(question string) tea.Cmd {
	q := strings.TrimSpace(question)
	if q == "" {
		m.info.err = "Enter a question first"
		return nil
	}
	if m.thread.id == "" {
		m.info.err = "Thread is not ready"
		return nil
	}
	seq := m.nextInfoSeq()
	m.info.seq = seq
	m.info.inputActive = false
	m.info.loading = true
	m.info.err = ""
	m.info.status = ""
	m.info.btwQuestion = q
	m.info.btwAnswer = ""
	m.info.body = []string{
		m.screen.dockTheme().paintBold(roleText, "Q: "+sanitizeText(q)),
		"",
		m.screen.dockTheme().paint(roleDim, "Thinking…"),
	}
	m.info.actions = []string{"Esc close"}
	params := rpc.BtwAskParams{ThreadID: m.thread.id, Question: q}
	return m.infoCall("btwAsk", rpc.MethodBtwAsk, params, new(rpc.BtwAskResult), seq)
}

func (m *model) applyBtwAsk(msg resultMsg) {
	if m.info == nil || m.info.kind != infoBtw || (msg.seq != 0 && msg.seq != m.info.seq) {
		return
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("Side question failed: %v", msg.err))
		m.info.actions = []string{"a ask again · Esc close"}
		return
	}
	result, ok := msg.value.(*rpc.BtwAskResult)
	if !ok {
		m.info.err = "Side question response has an unexpected shape"
		return
	}
	m.info.err = ""
	m.info.btwAnswer = result.Answer
	m.info.btwModel = sanitizeText(result.Model)
	m.info.body = m.renderBtwBody(m.info.btwQuestion, result.Answer, result.Model)
	m.info.scroll = 0
	m.info.actions = []string{"c copy · i insert quote · a ask again · Esc close"}
}

func (m *model) renderBtwBody(question, answer, modelName string) []string {
	th := m.screen.dockTheme()
	width := panelBodyWidth(&m.screen)
	body := m.screen.wrap("Q: "+sanitizeText(question), width)
	for i, line := range body {
		body[i] = th.paintBold(roleText, line)
	}
	body = append(body, "")
	for _, raw := range textLines(sanitizeText(answer)) {
		if raw == "" {
			body = append(body, "")
			continue
		}
		body = append(body, m.screen.wrap(raw, width)...)
	}
	if modelName != "" {
		body = append(body, "", th.paint(roleDim, "model: "+sanitizeText(modelName)))
	}
	return body
}

func (m *model) btwKey(key string) tea.Cmd {
	p := m.info
	switch key {
	case "c":
		if p.btwAnswer == "" {
			return nil
		}
		p.status = "Copied answer to clipboard"
		return tea.SetClipboard(p.btwAnswer)
	case "i":
		if p.btwAnswer == "" {
			return nil
		}
		quote := "> " + strings.ReplaceAll(strings.TrimSpace(p.btwAnswer), "\n", "\n> ")
		m.closeInfo()
		m.input.composer.insert(quote + "\n")
		return nil
	case "a":
		p.inputActive = true
		p.err = ""
		p.status = ""
		p.actions = []string{"Enter ask · Esc close"}
		m.input.field = textField{}
	}
	return nil
}

func (m *model) undoFilesCommand() tea.Cmd {
	if m.busyRefusal(confirmUndoFiles) || !m.threadReady() {
		return nil
	}
	params := rpc.UndoFilesParams{ThreadID: m.thread.id, DryRun: true}
	return m.call("undoFilesDryRun", rpc.MethodUndoFiles, params, new(rpc.UndoFilesResult), "")
}

func (m *model) applyUndoFilesDryRun(msg resultMsg) {
	result, ok := msg.value.(*rpc.UndoFilesResult)
	if !ok {
		m.unexpectedResult("undo-files")
		return
	}
	if len(result.Files) == 0 {
		m.noticef("no file changes from the last turn to undo")
		return
	}
	lines := make([]string, 0, len(result.Files)+1)
	if result.TurnID != "" {
		lines = append(lines, "Turn "+sanitizeText(result.TurnID))
	}
	for _, f := range result.Files {
		sha := sanitizeText(f.RestoredSHA)
		if len(sha) > 8 {
			sha = sha[:8]
		}
		lines = append(lines, sanitizeText(f.Path)+" · "+sha)
	}
	m.openConfirm(confirmation{
		kind:   confirmUndoFiles,
		id:     result.TurnID,
		title:  fmt.Sprintf("Restore %s from last turn?", pluralText(len(result.Files), "file")),
		lines:  lines,
		action: "Enter restore · Esc cancel",
	})
}

func (m *model) executeUndoFiles() tea.Cmd {
	params := rpc.UndoFilesParams{ThreadID: m.thread.id, DryRun: false}
	return m.call("undoFilesApply", rpc.MethodUndoFiles, params, new(rpc.UndoFilesResult), "")
}

func (m *model) applyUndoFilesDone(msg resultMsg) {
	result, ok := msg.value.(*rpc.UndoFilesResult)
	if !ok {
		m.unexpectedResult("undo-files")
		return
	}
	m.noticef("Restored %s from turn %s", pluralText(len(result.Files), "file"), cmp.Or(sanitizeText(result.TurnID), "last"))
}

func (m *model) bugCommand(argument string) tea.Cmd {
	note := strings.TrimSpace(argument)
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoBug,
		title:   "Bug report preview",
		actions: []string{"Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
		bugNote: note,
	})
	params := rpc.BugBundleParams{ThreadID: m.thread.id, Submit: false, Note: note}
	return m.infoCall("bugPreview", rpc.MethodBugBundle, params, new(rpc.BugBundleResult), seq)
}

func (m *model) applyBugResult(msg resultMsg) {
	if m.info == nil || m.info.kind != infoBug || (msg.seq != 0 && msg.seq != m.info.seq) {
		return
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("Bug bundle failed: %v", msg.err))
		return
	}
	result, ok := msg.value.(*rpc.BugBundleResult)
	if !ok {
		m.info.err = "Bug bundle response has an unexpected shape"
		return
	}
	m.info.err = ""
	m.info.bugResult = *result
	m.info.bugSubmitted = msg.op == "bugSubmit"
	m.info.armedAt = m.now()
	m.info.body = m.renderBugBody(*result, m.info.bugSubmitted)
	m.info.scroll = 0
	if m.info.bugSubmitted {
		m.info.actions = []string{"c copy issue URL · Esc close"}
		m.info.status = "GitHub issue submitted"
		return
	}
	m.info.actions = []string{"Enter submit GitHub issue · c copy bundle path · Esc close"}
}

func (m *model) renderBugBody(r rpc.BugBundleResult, submitted bool) []string {
	th := m.screen.dockTheme()
	lines := []string{
		th.paintBold(roleAddedText, "Tier 1 · Redacted local bundle ready"),
		"  Bundle: " + sanitizeText(r.BundlePath),
		fmt.Sprintf("  Redacted: %s", pluralText(r.RedactedCount, "secret")),
		"",
	}
	if submitted {
		lines = append(lines, th.paintBold(roleAddedText, "Tier 2 · GitHub issue submitted"))
		if r.IssueURL != "" {
			lines = append(lines, "  Issue: "+sanitizeText(r.IssueURL))
		}
		return lines
	}
	lines = append(lines,
		th.paintBold(roleWarningText, "Tier 2 · GitHub issue (opt-in)"),
		th.paint(roleDim, "  Review the local bundle before submitting."),
	)
	if r.IssueURL != "" {
		lines = append(lines, "  Preview URL: "+sanitizeText(r.IssueURL))
	}
	return lines
}

func (m *model) bugKey(key string) tea.Cmd {
	p := m.info
	switch key {
	case "c":
		target := p.bugResult.BundlePath
		label := "bundle path"
		if p.bugSubmitted && p.bugResult.IssueURL != "" {
			target, label = p.bugResult.IssueURL, "issue URL"
		}
		if target == "" {
			return nil
		}
		p.status = "Copied " + label + " to clipboard"
		return tea.SetClipboard(target)
	case "enter":
		if p.bugSubmitted || p.loading || !m.decisionArmed(p.armedAt) {
			return nil
		}
		seq := m.nextInfoSeq()
		p.seq, p.loading, p.err = seq, true, ""
		p.status = "Submitting GitHub issue…"
		params := rpc.BugBundleParams{ThreadID: m.thread.id, Submit: true, Note: p.bugNote}
		return m.infoCall("bugSubmit", rpc.MethodBugBundle, params, new(rpc.BugBundleResult), seq)
	}
	return nil
}

func (m *model) handoffCommand(argument string) tea.Cmd {
	if m.busyRefusal("handoff") || !m.threadReady() {
		return nil
	}
	goal := strings.TrimSpace(argument)
	if goal != "" {
		return m.call("handoff", rpc.MethodHandoff, rpc.HandoffParams{ThreadID: m.thread.id, Goal: goal}, new(rpc.HandoffResult), "")
	}
	m.openInfo(&infoPanel{
		kind:        infoHandoff,
		title:       "Handoff to a new thread",
		cursor:      -1,
		inputActive: true,
		inputLabel:  "goal: ",
		body:        []string{m.screen.dockTheme().paint(roleDim, "Enter the goal for the new linked thread, or press Enter for a summary handoff.")},
		actions:     []string{"Enter handoff · Esc cancel"},
	})
	return nil
}

func (m *model) sendHandoff(goal string) tea.Cmd {
	m.closeInfo()
	params := rpc.HandoffParams{ThreadID: m.thread.id, Goal: strings.TrimSpace(goal)}
	return m.call("handoff", rpc.MethodHandoff, params, new(rpc.HandoffResult), "")
}

func (m *model) applyHandoffResult(msg resultMsg) tea.Cmd {
	result, ok := msg.value.(*rpc.HandoffResult)
	if !ok {
		return m.unexpectedResult("handoff")
	}
	if result.NewThreadID == "" {
		m.errorf("handoff returned no target thread id")
		return nil
	}
	m.noticef("Handed off to %s", sanitizeText(result.NewThreadID))
	return m.resumeThread(result.NewThreadID)
}

func (m *model) mcpCommand() tea.Cmd {
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoMCP,
		title:   "MCP servers",
		actions: []string{"↑/↓ choose · Space toggle · r reconnect · Esc close"},
		cursor:  0,
		loading: true,
		seq:     seq,
	})
	return m.fetchMCPHealth(seq)
}

func (m *model) fetchMCPHealth(seq int) tea.Cmd {
	client, done, threadID := m.conn.client, m.conn.done, m.thread.id
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			return resultMsg{op: "mcpRead", seq: seq, err: errors.New("rpc client is not connected")}
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		var health mcpHealthResult
		err := client.Call(ctx, methodMCPHealth, mcpHealthParams{ThreadID: threadID}, &health)
		if err == nil {
			return resultMsg{op: "mcpRead", seq: seq, value: &health}
		}
		if rpcErr, ok := errors.AsType[*rpc.RPCError](err); ok && rpcErr.Code == rpc.CodeMethodNotFound {
			var status rpc.MCPStatusListResult
			if fallbackErr := client.Call(ctx, rpc.MethodMCPStatusList, rpc.MCPStatusListParams{ThreadID: threadID}, &status); fallbackErr == nil {
				return resultMsg{op: "mcpRead", seq: seq, value: mcpHealthFromStatus(status)}
			}
		}
		return resultMsg{op: "mcpRead", seq: seq, err: err}
	})
}

func mcpHealthFromStatus(status rpc.MCPStatusListResult) *mcpHealthResult {
	rows := make([]mcpHealthRow, 0, len(status.Data))
	for _, rt := range status.Data {
		st := cmp.Or(rt.RuntimeStatus, "connected")
		rows = append(rows, mcpHealthRow{
			Name:          rt.Name,
			Source:        rt.Source,
			Enabled:       st != "disabled",
			Healthy:       st == "connected",
			RuntimeStatus: st,
			AuthStatus:    rt.AuthStatus,
			ToolCount:     len(rt.Tools),
			Error:         rt.ToolsError,
		})
	}
	return &mcpHealthResult{Version: status.ConfigVersion, Servers: rows}
}

func (m *model) applyMCPRead(msg resultMsg) {
	if m.info == nil || m.info.kind != infoMCP || (msg.seq != 0 && msg.seq != m.info.seq) {
		return
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("MCP status failed: %v", msg.err))
		return
	}
	res, ok := msg.value.(*mcpHealthResult)
	if !ok {
		m.info.err = "MCP response has an unexpected shape"
		return
	}
	m.setMCPRows(res.Servers)
}

func (m *model) setMCPRows(rows []mcpHealthRow) {
	m.info.err = ""
	entries := make([]mcpEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, mcpEntry{
			name:          row.Name,
			source:        row.Source,
			enabled:       row.Enabled,
			editable:      row.Editable,
			healthy:       row.Healthy,
			runtimeStatus: cmp.Or(row.RuntimeStatus, "unknown"),
			authStatus:    row.AuthStatus,
			toolsCount:    row.ToolCount,
			toolsError:    row.Error,
			latencyMs:     row.LatencyMs,
		})
	}
	m.info.mcpItems = entries
	m.info.body = m.renderMCPBody(entries)
	if len(entries) == 0 {
		m.info.cursor = -1
		return
	}
	m.info.cursor = min(max(m.info.cursor, 0), len(entries)-1)
}

func (m *model) renderMCPBody(entries []mcpEntry) []string {
	th := m.screen.dockTheme()
	if len(entries) == 0 {
		return []string{th.paint(roleDim, "No MCP servers configured.")}
	}
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, m.renderMCPLine(e))
	}
	return lines
}

func (m *model) renderMCPLine(e mcpEntry) string {
	th := m.screen.dockTheme()
	status := cmp.Or(sanitizeText(e.runtimeStatus), "unknown")
	tone := mcpStatusRole(e, status)
	parts := []string{pluralText(e.toolsCount, "tool")}
	if e.authStatus != "" && e.authStatus != "unsupported" {
		parts = append(parts, sanitizeText(e.authStatus))
	}
	if e.latencyMs > 0 {
		parts = append(parts, fmt.Sprintf("%dms", e.latencyMs))
	}
	if e.toolsError != "" {
		parts = append(parts, sanitizeText(e.toolsError))
	}
	return th.paintBold(roleText, sanitizeText(e.name)) + " · " + th.paint(tone, status) + " · " + th.paint(roleDim, strings.Join(parts, " · "))
}

func mcpStatusRole(e mcpEntry, status string) role {
	switch {
	case e.toolsError != "" || status == "failed" || status == "error":
		return roleFailedText
	case !e.enabled || status == "disabled" || status == "disconnected" || status == "stopped":
		return roleDim
	default:
		return roleAddedText
	}
}

func (m *model) mcpKey(key string) tea.Cmd {
	switch key {
	case "r":
		return m.reconnectMCP()
	case "space", " ", "enter":
		return m.toggleMCPSelected()
	}
	return nil
}

func (m *model) toggleMCPSelected() tea.Cmd {
	p := m.info
	if p.cursor < 0 || p.cursor >= len(p.mcpItems) {
		return nil
	}
	item := p.mcpItems[p.cursor]
	if !item.editable {
		p.status = sanitizeText(item.name) + " is managed outside user settings"
		return nil
	}
	params := mcpToggleParams{ThreadID: m.thread.id, Name: item.name, Enabled: !item.enabled}
	seq := m.nextInfoSeq()
	p.seq, p.loading, p.err = seq, true, ""
	p.status = "Updating " + sanitizeText(item.name) + "…"
	return m.callRPC(methodMCPToggle, params, resultMsg{op: "mcpToggle", seq: seq, text: item.name, value: new(mcpToggleResult)})
}

func (m *model) reconnectMCP() tea.Cmd {
	p := m.info
	seq := m.nextInfoSeq()
	p.seq, p.loading, p.err = seq, true, ""
	p.status = "Reconnecting MCP servers…"
	params := mcpReconnectParams{ThreadID: m.thread.id}
	return m.callRPC(methodMCPReconnect, params, resultMsg{op: "mcpReconnect", seq: seq, value: new(mcpReconnectResult)})
}

func (m *model) applyMCPToggle(msg resultMsg) tea.Cmd {
	if m.info == nil || m.info.kind != infoMCP || (msg.seq != 0 && msg.seq != m.info.seq) {
		return nil
	}
	if msg.err != nil {
		m.info.loading = false
		m.info.err = sanitizeText(fmt.Sprintf("MCP toggle failed: %v", msg.err))
		return nil
	}
	res, ok := msg.value.(*mcpToggleResult)
	if !ok {
		m.info.loading = false
		m.info.err = "MCP toggle response has an unexpected shape"
		return nil
	}
	verb := "Disabled "
	if res.Enabled {
		verb = "Enabled "
	}
	m.info.status = verb + sanitizeText(cmp.Or(res.Name, msg.text))
	if res.RestartRequired {
		m.info.status += " (restart required)"
	}
	return m.fetchMCPHealth(m.info.seq)
}

func (m *model) applyMCPReconnect(msg resultMsg) {
	if m.info == nil || m.info.kind != infoMCP || (msg.seq != 0 && msg.seq != m.info.seq) {
		return
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(fmt.Sprintf("MCP reconnect failed: %v", msg.err))
		return
	}
	res, ok := msg.value.(*mcpReconnectResult)
	if !ok {
		m.info.err = "MCP reconnect response has an unexpected shape"
		return
	}
	m.setMCPRows(res.Servers)
	m.info.status = mcpReconnectStatus(res)
}

func mcpReconnectStatus(res *mcpReconnectResult) string {
	if len(res.RestartRequired) > 0 {
		return "Restart required for " + sanitizeText(strings.Join(res.RestartRequired, ", "))
	}
	if len(res.Reconnected) > 0 {
		return "Reconnected " + pluralText(len(res.Reconnected), "server")
	}
	return "Reconnected MCP servers"
}

func (m *model) keywordsCommand() tea.Cmd {
	m.openInfo(&infoPanel{
		kind:    infoKeywords,
		title:   "Magic keywords",
		actions: []string{"↑/↓ scroll · r refresh · Esc close"},
		cursor:  -1,
		body:    m.renderKeywordsBody(),
	})
	return m.loadKeywords()
}

func (m *model) keywordsPanelKey(key string) tea.Cmd {
	if key != "r" {
		return nil
	}
	m.info.status = "Refreshing keywords…"
	return m.loadKeywords()
}

func (m *model) refreshKeywordsPanel() {
	if m.info == nil || m.info.kind != infoKeywords {
		return
	}
	m.info.status = ""
	m.info.body = m.renderKeywordsBody()
}

func (m *model) renderKeywordsBody() []string {
	th := m.screen.dockTheme()
	matched := m.matchedKeywordWords()
	body := []string{th.paint(roleDim, "Active in current draft")}
	if len(matched) == 0 {
		body = append(body, th.paint(roleDim, "  None"))
	} else {
		body = append(body, "  "+th.paintBold(roleAccentText, strings.Join(matched, " · ")))
	}
	body = append(body, "", th.paint(roleDim, fmt.Sprintf("Loaded keywords (%d)", len(m.input.keywords))))
	if len(m.input.keywords) == 0 {
		return append(body, th.paint(roleDim, "  No magic keywords loaded."))
	}
	for _, kw := range m.input.keywords {
		word := sanitizeText(kw.Word)
		if word == "" {
			continue
		}
		mark := "  " + th.paint(roleText, word)
		if slices.Contains(matched, word) {
			mark += " " + th.paint(roleAccentText, "(active)")
		}
		body = append(body, mark)
	}
	return body
}

func (m *model) matchedKeywordWords() []string {
	if m.input.mode == inputShell || draftIsShellEscape(m.input.composer.Value()) {
		return nil
	}
	draft := m.input.composer.Value()
	var words []string
	for _, span := range m.draftSpans() {
		if span.start < 0 || span.end > len(draft) || span.start >= span.end {
			continue
		}
		word := sanitizeText(draft[span.start:span.end])
		if word != "" && !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	return words
}

func draftIsShellEscape(draft string) bool {
	trimmed := strings.TrimLeftFunc(draft, textinput.IsWhiteSpace)
	return strings.HasPrefix(trimmed, "!")
}

func (m *model) applyHumaneResult(msg resultMsg) (tea.Cmd, bool) {
	switch msg.op {
	case "presets":
		if msg.err != nil {
			m.errorf("preset list failed: %v", msg.err)
			return nil, true
		}
		return m.applyPresets(msg), true
	case "presetSet":
		return m.applyPresetSet(msg), true
	case "agentsRead":
		return m.applyAgentsRead(msg), true
	case "mcpToggle":
		return m.applyMCPToggle(msg), true
	default:
		if m.applyHumaneInfoResult(msg) {
			return nil, true
		}
		return m.applyHumaneThreadResult(msg)
	}
}

func (m *model) applyHumaneInfoResult(msg resultMsg) bool {
	switch msg.op {
	case "usageRead":
		m.applyUsageRead(msg)
	case "flowQuery":
		m.applyFlowQuery(msg)
	case "btwAsk":
		m.applyBtwAsk(msg)
	case "bugPreview", "bugSubmit":
		m.applyBugResult(msg)
	case "mcpRead":
		m.applyMCPRead(msg)
	case "mcpReconnect":
		m.applyMCPReconnect(msg)
	default:
		return false
	}
	return true
}

func (m *model) applyHumaneThreadResult(msg resultMsg) (tea.Cmd, bool) {
	switch msg.op {
	case "undoFilesDryRun":
		if msg.err != nil {
			m.errorf("undo-files failed: %v", msg.err)
			return nil, true
		}
		m.applyUndoFilesDryRun(msg)
		return nil, true
	case "undoFilesApply":
		if msg.err != nil {
			m.errorf("undo-files failed: %v", msg.err)
			return nil, true
		}
		m.applyUndoFilesDone(msg)
		return nil, true
	case "handoff":
		if msg.err != nil {
			m.errorf("handoff failed: %v", msg.err)
			return nil, true
		}
		return m.applyHandoffResult(msg), true
	case "modeCycle":
		m.applyModeCycleResult(msg)
		return nil, true
	default:
		return nil, false
	}
}
