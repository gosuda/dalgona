package tui

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

var exactCommands = map[string]bool{"exit": true, confirmClear: true}

func (m *model) executeSlash(name, argument string) tea.Cmd {
	if name == "exit" {
		m.quit()
		return nil
	}
	if cmd, handled := m.localSlashCommand(name, argument); handled {
		return cmd
	}
	if m.machineOffline() {
		return nil
	}
	if cmd, handled := m.slashPanelCommand(name, argument); handled {
		return cmd
	}
	if cmd, handled := m.slashArgumentCommand(name, argument); handled {
		return cmd
	}
	return m.executeThreadCommand(name)
}

func (m *model) slashArgumentCommand(name, argument string) (tea.Cmd, bool) {
	switch name {
	case "model":
		return m.modelCommand(argument), true
	case "resume":
		return m.resumeCommand(argument), true
	case "rename":
		return m.renameCommand(argument), true
	case "sandbox":
		return m.sandboxCommand(argument), true
	case copyKind:
		return m.copyCommand(argument), true
	default:
		return m.slashHumaneCommand(name, argument)
	}
}

func (m *model) slashHumaneCommand(name, argument string) (tea.Cmd, bool) {
	switch name {
	case "preset":
		return m.presetCommand(argument), true
	case "usage":
		return m.usageCommand(argument), true
	case "flow":
		return m.flowCommand(argument), true
	case "btw":
		return m.btwCommand(argument), true
	case "bug":
		return m.bugCommand(argument), true
	case "handoff":
		return m.handoffCommand(argument), true
	case "run":
		return m.runCommand(argument), true
	default:
		return nil, false
	}
}

func (m *model) localSlashCommand(name, argument string) (tea.Cmd, bool) {
	switch name {
	case "help":
		m.openHelp()
		return nil, true
	case confirmNew, confirmClear, confirmCompact:
		return m.executeThreadCommand(name), true
	case "machines":
	default:
		return nil, false
	}
	action := parseMachineAction(argument)
	if action.id == "" && (action.verb == "connect" || action.verb == "disconnect") {
		action.id = m.conn.link.Endpoint
	}
	return func() tea.Msg { return action }, true
}

func (m *model) slashPanelCommand(name, argument string) (tea.Cmd, bool) {
	switch name {
	case "login":
		return m.openLogin(argument), true
	case "advisor":
		return m.advisorCommand(argument), true
	case "mail":
		return m.mailCommand(argument), true
	case "settings":
		m.openSettings()
		return nil, true
	default:
		return m.slashHumanePanelCommand(name)
	}
}

func (m *model) slashHumanePanelCommand(name string) (tea.Cmd, bool) {
	switch name {
	case "agents":
		return m.agentsCommand(), true
	case "mcp":
		return m.mcpCommand(), true
	case "keywords":
		return m.keywordsCommand(), true
	default:
		return nil, false
	}
}

var busyThreadCommands = map[string]bool{
	"new": true, confirmClear: true, "resume": true, "compact": true, "tree": true, "revert": true,
	"fork": true, "review": true, confirmRewind: true, confirmUndoFiles: true, "handoff": true, "run": true,
}

func (m *model) executeThreadCommand(name string) tea.Cmd {
	if busyThreadCommands[name] && m.busyRefusal(name) {
		return nil
	}
	switch name {
	case confirmNew:
		m.openNewConfirm()
	case confirmClear:
		m.openClearConfirm()
	case confirmCompact:
		m.openCompactConfirm()
	case "tree", "revert", "fork":
		return m.executeTreeSlash(name)
	case "review":
		m.openReviewPanel()
	case confirmUndoFiles:
		return m.undoFilesCommand()
	}
	return nil
}

func (m *model) executeTreeSlash(name string) tea.Cmd {
	if name == "revert" {
		return m.treeCommand("revertTree")
	}
	if name == "fork" {
		return m.treeCommand("forkTree")
	}
	return m.treeCommand("tree")
}

func (m *model) openNewConfirm() {
	c := confirmation{kind: confirmNew, title: "Start a new thread?", action: "Enter start · Esc keep"}
	if n := len(m.queue); n > 0 {
		c.lines = []string{fmt.Sprintf("The new thread receives %s.", pluralText(n, "follow-up"))}
	}
	m.openConfirm(c)
}

func (m *model) openClearConfirm() {
	if !m.threadReady() {
		return
	}
	m.openConfirm(confirmation{
		kind:   confirmClear,
		id:     m.thread.id,
		title:  "Clear the model context?",
		lines:  []string{"Earlier messages stay visible.", "The model starts without them."},
		action: "Enter clear · Esc keep",
	})
}

func (m *model) openCompactConfirm() {
	c := confirmation{kind: confirmCompact, title: "Compact the context?", action: "Enter compact · Esc keep"}
	if fraction, ok := contextFraction(m.thread.usage); ok {
		c.lines = []string{fmt.Sprintf("ctx %d%%", int(math.Round(fraction*100)))}
	}
	m.openConfirm(c)
}

func (m *model) openReviewPanel() {
	m.openList(&listPanel{kind: "review", title: "Review changes", efforts: map[string]effortPick{}, items: []listItem{
		{id: reviewUncommitted, label: "Uncommitted changes"},
		{id: reviewBase, label: "Base branch"},
		{id: reviewCommit, label: "Commit"},
		{id: reviewCustom, label: "Custom"},
	}})
}

const (
	reviewUncommitted = "uncommittedChanges"
	reviewBase        = "baseBranch"
	reviewCommit      = "commit"
	reviewCustom      = "custom"
)

func (m *model) reviewStart(target, text string) tea.Cmd {
	if m.busyRefusal("review") {
		return nil
	}
	params := rpc.ReviewStartParams{ThreadID: m.thread.id, Target: rpc.ReviewTarget{Type: target}}
	switch target {
	case reviewBase:
		params.Target.Branch = text
	case reviewCommit:
		params.Target.SHA = text
	case reviewCustom:
		params.Target.Instructions = text
	}
	return m.call("review", "review/start", params, new(rpc.ReviewStartResponse), "")
}

func (m *model) advisorCommand(argument string) tea.Cmd {
	params := rpc.DalgonaAdvisorStatusParams{ThreadID: m.thread.id}
	switch argument {
	case "":
		return m.listCall("advisorPanel", "dalgona/advisor/status", params, new([]rpc.AdvisorState))
	case "status":
		return m.call("advisorStatus", "dalgona/advisor/status", params, new([]rpc.AdvisorState), "")
	case "reset":
		return m.call("advisorReset", "dalgona/advisor/reset", params, nil, "")
	default:
		m.noticef("usage: /advisor to turn the advisor on or off, /advisor status, or /advisor reset")
		return nil
	}
}

func (m *model) modelCommand(argument string) tea.Cmd {
	if argument != "" {
		return m.setModel(argument)
	}
	result := new(rpc.ModelListResponse)
	return m.listCall("models", "model/list", rpc.ModelListParams{}, result)
}

func (m *model) setModel(id string) tea.Cmd {
	params := rpc.ConfigValueWriteParams{KeyPath: "model", MergeStrategy: "replace", Value: id}
	return m.call("modelSet", "config/value/write", params, nil, id)
}

func (m *model) renameCommand(title string) tea.Cmd {
	if title == "" {
		m.noticef("usage: /rename <title>")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	params := rpc.ThreadNameSetParams{ThreadID: m.thread.id, Name: title}
	return m.call("rename", "thread/name/set", params, nil, title)
}

func (m *model) runCommand(argument string) tea.Cmd {
	if m.busyRefusal("run") {
		return nil
	}
	target, prompt, ok := parseRunArgs(argument)
	if !ok || !validRunTarget(target) {
		m.noticef("usage: /run <boost|teamwork|swarm|path.star> [prompt]")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	params := rpc.RecipeRunParams{
		ThreadID: m.thread.id,
		Target:   target,
		Prompt:   prompt,
		Cwd:      m.workDir(),
	}
	return m.call("recipeRun", rpc.MethodRecipeRun, params, new(rpc.RecipeRunResult), target)
}

func parseRunArgs(argument string) (target, prompt string, ok bool) {
	trimmed := strings.TrimSpace(argument)
	if trimmed == "" {
		return "", "", false
	}
	idx := strings.IndexFunc(trimmed, textinput.IsWhiteSpace)
	if idx < 0 {
		return trimmed, "", true
	}
	return trimmed[:idx], strings.TrimSpace(trimmed[idx:]), true
}

func validRunTarget(target string) bool {
	switch target {
	case "boost", "teamwork", "swarm":
		return true
	}
	return strings.HasSuffix(target, ".star") && len(target) > len(".star")
}

func (m *model) resumeCommand(argument string) tea.Cmd {
	if m.busyRefusal("resume") {
		return nil
	}
	if argument != "" {
		return m.resumeThread(argument)
	}
	result := new(rpc.ThreadListResponse)
	return m.listCall("threads", "thread/list", rpc.ThreadListParams{Limit: 50}, result)
}

func (m *model) resumeThread(id string) tea.Cmd {
	target := ""
	if id != m.thread.id || (m.conn.link.Endpoint != "" && !m.conn.threadOpen) {
		target = id
	}
	seq := m.resetPendingResume(target)
	revision := m.thread.turnRevision
	client, done := m.conn.client, m.conn.done
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			return resultMsg{op: "resumed", seq: seq, err: errors.New("rpc client is not connected")}
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		var resumed rpc.ThreadResumeResponse
		if err := client.Call(ctx, "thread/resume", rpc.ThreadResumeParams{ThreadID: id}, &resumed); err != nil {
			return resultMsg{op: "resumed", seq: seq, err: err}
		}
		return resultMsg{op: "resumed", seq: seq, value: &resumedThread{
			Thread: resumed.Thread, EffectiveSandbox: resumed.EffectiveSandbox,
			effort: resumed.ReasoningEffort, turnEffort: resumed.TurnEffort, turnEffortAuto: resumed.TurnEffortAuto, turnRevision: &revision,
			approval: resumed.ApprovalPolicy, sandbox: resumed.Sandbox.Type, sandboxFallback: resumed.SandboxFallback, model: resumed.Model, cwd: resumed.Cwd, resumeSeq: seq,
		}}
	})
}

func (m *model) callSeq(seq int, op, method string, params, result any) tea.Cmd {
	return m.callRPC(method, params, resultMsg{op: op, seq: seq, value: result})
}

func (m *model) listCall(op, method string, params, result any) tea.Cmd {
	m.listSeq++
	return m.callSeq(m.listSeq, op, method, params, result)
}

func (m *model) treeCommand(op string) tea.Cmd {
	params := rpc.ThreadTreeParams{ThreadID: m.thread.id}
	result := new(rpc.ThreadTreeResponse)
	return m.listCall(op, "dalgona/thread/tree", params, result)
}

func (m *model) busyRefusal(name string) bool {
	word := busyWord(m.thread.state)
	if word == "" {
		return false
	}
	label := "/" + name
	if name == confirmRewind {
		label = name
	}
	m.noticef("%s is unavailable while a turn is %s; wait for it to finish or interrupt it first", label, word)
	return true
}

func busyWord(state string) string {
	switch state {
	case stateRunning:
		return "working"
	case stateAwaitingApproval:
		return "waiting for approval"
	case stateAwaitingInput:
		return "waiting for an answer"
	default:
		return ""
	}
}

type command struct {
	name    string
	args    string
	summary string
}

var commands = []command{
	{name: "model", args: "[id]", summary: "Choose a model, or set one by id"},
	{name: "resume", args: "[id]", summary: "Search threads or open a thread by id"},
	{name: "machines", args: "[action]", summary: "Browse, connect, select, or add machines"},
	{name: "rename", args: "<title>", summary: "Name this thread"},
	{name: "new", summary: "Start a new thread"},
	{name: "compact", summary: "Compact the context of this thread"},
	{name: confirmClear, summary: "Clear model context and keep thread history"},
	{name: "login", args: "[provider]", summary: "Sign in to a provider"},
	{name: "tree", summary: "Show the turns of this thread and move to one"},
	{name: "revert", summary: "Revert this thread to before a turn"},
	{name: "fork", summary: "Fork this thread at a turn you pick"},
	{name: "advisor", args: "[status|reset]", summary: "Turn the advisor on or off, show its status, or reset it"},
	{name: "mail", args: "[on|off]", summary: "Show the mail status, or turn run-on-mail on or off"},
	{name: "review", summary: "Review uncommitted changes, a branch, or a commit"},
	{name: "copy", args: "[code|cmd]", summary: "Copy an answer, a code block, or a command"},
	{name: "preset", args: "[name]", summary: "Choose a preset or decider, or set a preset by name"},
	{name: "usage", args: "[refresh]", summary: "Show spend ledger and provider quotas"},
	{name: "flow", args: "[symbol|path]", summary: "Show 1-hop callers of changed symbols"},
	{name: "agents", summary: "Show subagent workers and open topology"},
	{name: "run", args: "<target> [prompt]", summary: "Run a recipe (boost, teamwork, swarm, or path.star)"},
	{name: "btw", args: "[question]", summary: "Ask a side question without touching the transcript"},
	{name: "undo-files", summary: "Preview and restore files from the last turn"},
	{name: "bug", args: "[note]", summary: "Create a redacted bug bundle and optional issue"},
	{name: "handoff", args: "[goal]", summary: "Hand off this thread to a new linked thread"},
	{name: "mcp", summary: "Inspect, toggle, or reconnect MCP servers"},
	{name: "keywords", summary: "Inspect active magic keywords"},
	{name: "sandbox", args: "[mode]", summary: "Inspect or change the thread sandbox mode"},
	{name: "settings", summary: "Show settings"},
	{name: "help", summary: "Show keys"},
	{name: "exit", summary: "Exit the terminal interface"},
}

type slashKind int

const (
	slashCommand slashKind = iota
	slashPrompt
	slashUnknown
)

func (c editor) slashParts() (name, arg string, kind slashKind) {
	start := slashStart(c.text)
	if start < 0 {
		return "", c.Expanded(), slashPrompt
	}
	if len(c.text) > start+1 && c.text[start+1] == '/' {
		return "", c.expandRange(0, start) + c.expandRange(start+1, len(c.text)), slashPrompt
	}
	end := slashTokenEnd(c, start+1)
	name = string(c.text[start+1 : end])
	switch {
	case strings.Contains(name, "/"):
		return "", c.Expanded(), slashPrompt
	case !slices.ContainsFunc(commands, func(c command) bool { return c.name == name }):
		return name, "", slashUnknown
	}
	rest, ok := slashArgument(c.text[end:])
	if !ok {
		return name, "", slashUnknown
	}
	return name, c.expandRange(len(c.text)-len(rest), len(c.text)), slashCommand
}

func slashTokenEnd(c editor, from int) int {
	for i := from; i < len(c.text); i++ {
		if textinput.IsWhiteSpace(c.text[i]) || c.hasChipsAt(i) {
			return i
		}
	}
	return len(c.text)
}

func slashArgument(rest []rune) ([]rune, bool) {
	switch {
	case len(rest) == 0:
		return nil, true
	case rest[0] == ' ':
		rest = rest[1:]
	case textinput.IsWhiteSpace(rest[0]):
		return nil, false
	}
	if textinput.Blank(string(rest)) {
		return nil, true
	}
	return rest, true
}

func slashStart(text []rune) int {
	start := slices.IndexFunc(text, func(r rune) bool { return !textinput.IsWhiteSpace(r) })
	if start < 0 || text[start] != '/' {
		return -1
	}
	return start
}

func (c editor) slashStart() int {
	i := 0
	for i < len(c.text) && c.text[i] == ' ' && !c.hasChipsAt(i) {
		i++
	}
	return i
}
