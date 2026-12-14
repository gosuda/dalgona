package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

var errNestedSpawn = errors.New("agent: subagents cannot spawn subagents")

const (
	maxChildren       = 4
	yieldNudge        = "Call yield now: data on success, error on failure."
	noYieldPrefix     = "subagent ended without yield; last message: "
	lastMessageLength = 2000
)

type childStage int

const (
	stageRunning childStage = iota + 1
	stageNeedsPrompt
	stageNeedsNudge
	stageYielded
	stageGaveUp
)

type childReport struct {
	stage  childStage
	result tool.Result
	damage error
}

func (t *Thread) withThreadTools(tools []tool.Tool) []tool.Tool {
	if t.created.Advisor != "" {
		return tools
	}
	if t.created.Parent != "" {
		return t.registerBuiltinTools(append(tools, yieldTool{}))
	}
	tools = t.registerBuiltinTools(append(tools, asktool.New(t)))
	if t.host.cfg.Product == config.ProductDalgona {
		return append(tools, taskTool{t: t})
	}
	return tools
}

func (t *Thread) spawnChild(ctx context.Context, callID string, req TaskRequest) (tool.Result, error) {
	if t.created.Parent != "" {
		return tool.Result{}, errNestedSpawn
	}
	if err := validateTaskRequest(req); err != nil {
		return tool.Result{}, err
	}
	id, err := t.childID(ctx, callID)
	if err != nil {
		return tool.Result{}, err
	}
	slots := t.slots()
	if err = slots.take(ctx, id); err != nil {
		return tool.Result{}, err
	}
	defer slots.give(id)
	child, err := t.childFor(ctx, callID, id, req)
	if err != nil {
		return tool.Result{}, cancellationCause(ctx, err)
	}
	result, err := t.supervise(ctx, child, req.Prompt)
	err = cancellationCause(ctx, err)
	if err != nil {
		t.releaseChildSlot(ctx, slots, child)
	}
	return result, err
}

func (t *Thread) releaseChildSlot(ctx context.Context, slots *slotGroup, child *Thread) {
	status, serr := child.Status()
	if ctx.Err() == nil && (serr != nil || !status.Busy) {
		return
	}
	child.Interrupt()
	if serr == nil && status.Busy && slots.share(child.id) {
		t.host.slots.releaseWhenIdle(slots, child)
	}
}

func cancellationCause(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil {
		return err
	}
	cause := context.Cause(ctx)
	if cause == nil || errors.Is(err, cause) {
		return err
	}
	if errors.Is(err, ctx.Err()) {
		return cause
	}
	return errors.Join(cause, err)
}

func unescapedCall(callID string) string {
	if raw, err := url.PathUnescape(callID); err == nil {
		return raw
	}
	return callID
}

func (t *Thread) childID(ctx context.Context, callID string) (string, error) {
	v, err := t.view(ctx)
	if err != nil {
		return "", err
	}
	if id, spawned := childOf(v.state, unescapedCall(callID)); spawned {
		return id, nil
	}
	return t.host.newThreadID(), nil
}

func (t *Thread) childFor(ctx context.Context, callID, id string, req TaskRequest) (*Thread, error) {
	child, err := t.resolveChild(ctx, callID, id, req)
	if err == nil && req.OnChildCreated != nil {
		req.OnChildCreated(child.id)
	}
	t.notifyChildStarted(child, req, err)
	return child, err
}

func (t *Thread) resolveChild(ctx context.Context, callID, id string, req TaskRequest) (*Thread, error) {
	callID = unescapedCall(callID)
	v, err := t.view(ctx)
	if err != nil {
		return nil, err
	}
	if recorded, found := childOf(v.state, callID); found && t.host.hasChildThread(recorded) {
		return t.host.Resume(ctx, recorded)
	}
	spec, err := t.childSpec(ctx, req, t.host.effectiveSettings(t.created, v.records, t.host.Config()))
	if err != nil {
		return nil, err
	}
	id, err = t.journalChild(ctx, callID, id, spec)
	if err != nil {
		return nil, err
	}
	return t.host.openChild(ctx, spec, id, inheritedSandboxEvents(t.id, v)...)
}

func inheritedSandboxEvents(parentID string, v view) []event.Event {
	var out []event.Event
	if v.state.SandboxChoice.Choice != "" {
		out = append(out, v.state.SandboxChoice)
	}
	if len(v.state.SandboxRoots) == 0 {
		return out
	}
	byRoot := make(map[string]event.SandboxRootGranted, len(v.state.SandboxRoots))
	for _, item := range v.records {
		if grant, ok := item.Event.(event.SandboxRootGranted); ok {
			byRoot[grant.Root] = grant
		}
	}
	for _, root := range v.state.SandboxRoots {
		if grant, ok := byRoot[root]; ok {
			out = append(out, grant)
			continue
		}
		out = append(out, event.SandboxRootGranted{RequestID: "inherited:" + parentID, Root: root})
	}
	return out
}

func (t *Thread) journalChild(ctx context.Context, callID, id string, spec ThreadSpec) (string, error) {
	tools, err := t.childTools(ctx)
	if err != nil {
		return "", err
	}
	result, err := ask(ctx, t, func(a *actor) childAdmission {
		if existing, found := childOf(a.state, callID); found {
			return childAdmission{id: existing}
		}
		if budgetErr := a.checkSubagentBudget(); budgetErr != nil {
			return childAdmission{err: budgetErr}
		}
		_, appendErr := a.append(ctx, event.ChildSpawned{CallID: callID, ChildID: id, Runner: spec.Runner, Tools: tools, MailHop: a.turnMailHop(a.state.TurnID)})
		return childAdmission{id: id, err: appendErr}
	})
	return result.id, errors.Join(err, result.err)
}

type childAdmission struct {
	id  string
	err error
}

func (a *actor) checkSubagentBudget() error {
	used := 0
	for _, record := range a.records {
		switch record.Event.(type) {
		case event.TurnStarted:
			used = 0
		case event.ChildSpawned:
			used++
		}
	}
	maximum := cmp.Or(a.t.host.cfg.Config.MaxSubagentStarts, 32)
	if used >= maximum {
		return fmt.Errorf("subagent budget exhausted: %d of %d starts used", used, maximum)
	}
	return nil
}

func (t *Thread) notifyChildStarted(child *Thread, req TaskRequest, err error) {
	if err != nil || t.host.cfg.OnChildStarted == nil {
		return
	}
	if req.Advisor || childAdvisorConfigured(t.host.Config()) {
		t.host.cfg.OnChildStarted(child, req)
	}
}

func childAdvisorConfigured(cfg config.Config) bool {
	if !cfg.Advisor.Enabled {
		return false
	}
	if cfg.Advisor.Subagents {
		return true
	}
	for _, spec := range cfg.Advisors {
		if spec.Subagents == config.AdvisorSubagentsOn {
			return true
		}
	}
	return false
}

func childOf(state event.State, callID string) (string, bool) {
	for id, child := range state.Children {
		if child.CallID == callID {
			return id, true
		}
	}
	return "", false
}

func (t *Thread) childSpec(ctx context.Context, req TaskRequest, current Settings) (ThreadSpec, error) {
	if err := validateTaskEditStyle(req.EditStyle); err != nil {
		return ThreadSpec{}, err
	}
	spec := ThreadSpec{
		Cwd: cmp.Or(req.Cwd, t.created.Cwd), Model: current.Model, Approval: current.Approval,
		Sandbox: current.Sandbox, Runner: cmp.Or(req.Runner, t.created.Runner), Parent: t.id,
		Effort:              config.Reasoning(req.Effort),
		ReadOnly:            req.ReadOnly || t.created.ReadOnly,
		DisableThreadSearch: t.created.DisableThreadSearch,
		Profile:             cmp.Or(req.EditStyle, current.EditStyle, t.created.Profile),
	}
	if req.Model == "" {
		return spec, nil
	}
	resolved, err := t.host.taskRole(ctx, t.id, req.Model, current.Model)
	if err != nil {
		return spec, err
	}
	spec.Model = resolved.Model
	if spec.Effort == "" || strings.Contains(req.Model, "/") && resolved.Effort != "" {
		spec.Effort = config.Reasoning(resolved.Effort)
	}
	return spec, nil
}

func (h *Host) hasChildThread(id string) bool {
	h.hostStateMu.Lock()
	_, exists := h.sessions[id]
	h.hostStateMu.Unlock()
	return exists
}

func (h *Host) openChild(ctx context.Context, spec ThreadSpec, id string, inherited ...event.Event) (*Thread, error) {
	if h.hasChildThread(id) {
		return h.Resume(ctx, id)
	}
	return h.startSessionWith(ctx, spec, id, inherited...)
}

func (t *Thread) supervise(ctx context.Context, child *Thread, prompt string) (tool.Result, error) {
	v, err := t.view(ctx)
	if err != nil {
		return tool.Result{}, err
	}
	hop := v.state.Children[child.id].MailHop
	for {
		report, err := ask(ctx, child, func(a *actor) childReport { return a.childReport() })
		if err != nil {
			return tool.Result{}, err
		}
		switch report.stage {
		case stageYielded, stageGaveUp:
			return report.result, report.damage
		case stageNeedsPrompt:
			err = child.submitAt(ctx, Input{Kind: InputPrompt, Text: prompt}, hop)
		case stageNeedsNudge:
			err = child.submitAt(ctx, Input{Kind: InputFollowup, Text: yieldNudge, Verbatim: true}, hop)
		case stageRunning:
			err = waitTurnEnd(ctx, child)
		}
		if err != nil {
			return tool.Result{}, err
		}
	}
}

func waitTurnEnd(ctx context.Context, child *Thread) error {
	updates := child.Subscribe()
	defer func() {
		if updates != nil {
			child.Unsubscribe(updates)
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		status, err := child.Status()
		if err != nil || !status.Busy {
			return cancellationCause(ctx, err)
		}
		updates, err = nextSpawnUpdate(ctx, child, updates, status.Closing)
		if err != nil {
			return err
		}
	}
}

func nextSpawnUpdate(ctx context.Context, child *Thread, updates <-chan Update, closing bool) (<-chan Update, error) {
	if closing && updates != nil {
		child.Unsubscribe(updates)
		updates = nil
	}
	select {
	case _, open := <-updates:
		if !open {
			if child.isClosing() {
				return nil, nil
			}
			return child.Subscribe(), nil
		}
		return updates, nil
	case <-child.stopped:
		if ctx.Err() != nil {
			return updates, context.Cause(ctx)
		}
		_, err := child.Status()
		return updates, cmp.Or(err, ErrClosed)
	case <-ctx.Done():
		return updates, context.Cause(ctx)
	}
}

func (a *actor) childReport() childReport {
	if a.damage != nil {
		return childReport{stage: stageGaveUp, result: tool.Result{Output: []byte(a.damage.Error())}, damage: a.damage}
	}
	if a.busy || a.state.TurnID != "" {
		return childReport{stage: stageRunning}
	}
	history := scanChild(a.records)
	switch {
	case history.prompts == 0:
		return childReport{stage: stageNeedsPrompt}
	case history.yield != nil:
		return childReport{stage: stageYielded, result: a.t.yieldResult(*history.yield, history.label)}
	case !history.nudged:
		return childReport{stage: stageNeedsNudge}
	case history.turn.Status == statusFailed:
		return childReport{stage: stageGaveUp, result: tool.Result{Output: []byte(taskErrorText(history.failure()))}}
	default:
		return a.noYieldReport(history.last)
	}
}

func (a *actor) noYieldReport(last event.AssistantMessage) childReport {
	text, err := a.t.host.loadText(last.Text, last.TextBlob)
	if err != nil {
		a.t.host.log.Warn("agent: load the last subagent message", "thread", a.t.id, "error", err)
	}
	return childReport{stage: stageGaveUp, result: tool.Result{Output: []byte(noYieldPrefix + previewRunes(text, lastMessageLength))}}
}

type childHistory struct {
	prompts int
	nudged  bool
	yield   *event.ToolStarted
	turn    event.TurnCompleted
	last    event.AssistantMessage
	yields  map[string]event.ToolStarted
	models  map[string]string
}

func (h childHistory) label(turnID, text string) string {
	if model := h.models[turnID]; model != "" {
		return model + ": " + text
	}
	return text
}

func (h childHistory) failure() string {
	return "child turn failed: " + h.label(h.turn.TurnID, h.turn.Error)
}

func scanChild(records []event.Seqd) childHistory {
	history := childHistory{yields: make(map[string]event.ToolStarted), models: make(map[string]string)}
	for _, item := range records {
		history.add(item.Event, records)
	}
	return history
}

func (h *childHistory) add(e event.Event, records []event.Seqd) {
	switch value := e.(type) {
	case event.UserMessage:
		h.prompts++
		h.nudged = h.nudged || isYieldReminder(records, value)
	case event.TurnCompleted:
		h.turn = value
	case event.TurnEffort:
		if _, ok := h.models[value.TurnID]; !ok {
			h.models[value.TurnID] = value.Model
		}
	case event.AssistantMessage:
		h.last = value
		if value.Model != "" {
			h.models[value.TurnID] = value.Model
		}
	default:
		h.trackYield(e)
	}
}

func (h *childHistory) trackYield(e event.Event) {
	switch value := e.(type) {
	case event.ToolStarted:
		if value.Tool == tool.YieldName {
			h.yields[value.CallID] = value
		}
	case event.ToolCompleted:
		if started, ok := h.yields[value.CallID]; ok && value.OK {
			h.yield = &started
		}
	}
}

func (t *Thread) yieldResult(started event.ToolStarted, label func(string, string) string) tool.Result {
	args, err := t.host.loadRaw(started.Args, started.ArgsBlob)
	if err != nil {
		return tool.Result{Output: []byte(taskErrorText(err.Error()))}
	}
	parsed, err := parseYield(args)
	switch {
	case err != nil:
		return tool.Result{Output: []byte(taskErrorText(err.Error()))}
	case parsed.IsError:
		return tool.Result{Output: []byte(taskErrorText(label(started.TurnID, parsed.Error)))}
	default:
		return tool.Result{Output: []byte(taskDataText(parsed.Data)), OK: true}
	}
}

func previewRunes(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(len(runes), limit)])
}

func yieldedIn(v view, calls []event.ToolCall) bool {
	outputs := make(map[string]bool, len(calls))
	for _, item := range v.records {
		if done, ok := item.Event.(event.ToolCompleted); ok {
			outputs[done.CallID] = done.OK
		}
	}
	for _, call := range calls {
		if call.Name == tool.YieldName && outputs[call.ID] {
			return true
		}
	}
	return false
}
