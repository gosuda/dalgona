package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const defaultListLimit = 50

func nowMillis() int64 { return time.Now().UnixMilli() }

func unixSeconds(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func provider(model string) string {
	name, _, _ := strings.Cut(model, "/")
	return name
}

func approvalMode(policy string) (config.Approval, error) {
	switch policy {
	case "":
		return "", nil
	case "never", string(config.ApprovalYolo):
		return config.ApprovalYolo, nil
	case "on-request", "on-failure", string(config.ApprovalAuto):
		return config.ApprovalAuto, nil
	case "untrusted", string(config.ApprovalAsk):
		return config.ApprovalAsk, nil
	}
	return "", invalidParams("unsupported approvalPolicy " + policy)
}

func readApprovalPolicy(d *jsontext.Decoder) (string, error) {
	if d.PeekKind() != jsontext.KindBeginObject {
		return rpc.ReadString(d)
	}
	granular := false
	err := rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		granular = granular || name == "granular"
		return d.SkipValue()
	})
	if err == nil && !granular {
		err = errors.New("an approval policy object must be granular")
	}
	return string(config.ApprovalAsk), err
}

func sandboxMode(mode string) (config.SandboxMode, error) {
	switch mode {
	case "":
		return "", nil
	case "danger-full-access", string(config.SandboxOff):
		return config.SandboxOff, nil
	case string(config.SandboxReadOnly):
		return config.SandboxReadOnly, nil
	case string(config.SandboxWorkspaceWrite):
		return config.SandboxWorkspaceWrite, nil
	}
	return "", invalidParams("unsupported sandbox " + mode)
}

func policyName(approval string) string {
	switch config.Approval(approval) {
	case config.ApprovalYolo:
		return "never"
	case config.ApprovalAsk:
		return "untrusted"
	case config.ApprovalAuto:
		return "on-request"
	}
	return "on-request"
}

func sandboxModeName(sandbox string) string {
	switch config.SandboxMode(sandbox) {
	case config.SandboxOff:
		return "danger-full-access"
	case config.SandboxReadOnly:
		return "read-only"
	case config.SandboxWorkspaceWrite:
		return "workspace-write"
	}
	return "workspace-write"
}

func runnerSandboxMode(mode config.SandboxMode) runner.SandboxMode {
	switch mode {
	case config.SandboxOff:
		return runner.SandboxOff
	case config.SandboxReadOnly:
		return runner.SandboxReadOnly
	case config.SandboxWorkspaceWrite:
		return runner.SandboxWorkspaceWrite
	}
	return runner.SandboxWorkspaceWrite
}

func runnerNetworkMode(network config.SandboxNetwork) runner.NetworkMode {
	switch network {
	case config.SandboxNetworkDeny:
		return runner.NetworkDeny
	case config.SandboxNetworkAllow:
		return runner.NetworkAllow
	}
	return runner.NetworkAllow
}

func sandboxPolicyFromMode(mode config.SandboxMode, compiled *runner.CompiledPolicy) rpc.SandboxPolicy {
	if compiled != nil {
		netAccess := compiled.Network != runner.NetworkDeny
		switch compiled.Confinement.Mode {
		case runner.SandboxOff:
			return rpc.SandboxPolicy{Type: "dangerFullAccess"}
		case runner.SandboxReadOnly:
			return rpc.SandboxPolicy{Type: "readOnly", NetworkAccess: &netAccess}
		case runner.SandboxWorkspaceWrite:
			return rpc.SandboxPolicy{Type: "workspaceWrite", WritableRoots: compiled.WritableRoots, NetworkAccess: &netAccess}
		}
	}
	switch mode {
	case config.SandboxOff:
		return rpc.SandboxPolicy{Type: "dangerFullAccess"}
	case config.SandboxReadOnly:
		return rpc.SandboxPolicy{Type: "readOnly"}
	case config.SandboxWorkspaceWrite:
		return rpc.SandboxPolicy{Type: "workspaceWrite"}
	}
	return rpc.SandboxPolicy{Type: "workspaceWrite"}
}

func skippedRootsOf(items []runner.SkippedRoot) []rpc.SkippedRoot {
	if len(items) == 0 {
		return nil
	}
	out := make([]rpc.SkippedRoot, len(items))
	for i, item := range items {
		out[i] = rpc.SkippedRoot{Path: item.Path, Reason: item.Reason}
	}
	return out
}

func effectiveSandboxOf(compiled runner.CompiledPolicy) *rpc.EffectiveSandbox {
	return &rpc.EffectiveSandbox{
		Mode:          string(compiled.Confinement.Mode),
		Network:       string(compiled.Confinement.Network),
		NetworkDetail: compiled.Confinement.NetworkDetail,
		WritableRoots: slices.Clone(compiled.Confinement.WritableRoots),
		SkippedRoots:  skippedRootsOf(compiled.Confinement.SkippedRoots),
		OuterSandbox:  compiled.Confinement.OuterSandbox,
	}
}

func effortName(reasoning config.Reasoning) string {
	if reasoning == config.ReasoningDefault {
		return ""
	}
	return string(reasoning)
}

func effortMode(value string) (config.Reasoning, error) {
	switch config.Reasoning(value) {
	case "":
		return "", nil
	case config.ReasoningAuto, config.ReasoningLow, config.ReasoningMedium, config.ReasoningHigh, config.ReasoningXHigh, config.ReasoningMax:
		return config.Reasoning(value), nil
	case config.ReasoningDefault:
		return "", invalidParams("unsupported model_reasoning_effort " + value)
	}
	return "", invalidParams("unsupported model_reasoning_effort " + value)
}

func threadStatus(thread *agent.Thread) rpc.ThreadStatus {
	status, err := thread.Status()
	if err != nil {
		return rpc.ThreadStatus{Type: "systemError"}
	}
	switch status.State {
	case event.StatusTurnRunning:
		if status.Questions > 0 {
			return rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnUserInput"}}
		}
		return rpc.ThreadStatus{Type: "active", ActiveFlags: []string{}}
	case event.StatusAwaitingApproval:
		return rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	case event.StatusDamaged:
		return rpc.ThreadStatus{Type: "systemError"}
	case event.StatusIdle:
	}
	return rpc.ThreadStatus{Type: "idle"}
}

func (s *server) info(id string) (agent.ThreadInfo, bool) {
	for _, info := range s.host.AllThreads() {
		if info.ID == id {
			return info, true
		}
	}
	return agent.ThreadInfo{}, false
}

func (s *server) threadObject(info agent.ThreadInfo, status rpc.ThreadStatus, turns []rpc.Turn) rpc.Thread {
	if turns == nil {
		turns = []rpc.Turn{}
	}
	return rpc.Thread{
		ID: info.ID, SessionID: info.ID, Name: info.Name, Preview: info.Preview,
		Model: info.Model, ModelProvider: provider(info.Model),
		CreatedAt: unixSeconds(info.Created), UpdatedAt: unixSeconds(info.Updated),
		Cwd: info.Cwd, CLIVersion: config.Version(), Source: "appServer", Status: status,
		ParentThreadID: info.Parent, ForkedFromID: info.ForkOf, Turns: turns,
	}
}

func (s *server) requireThread(id string) error {
	if id == "" {
		return invalidParams("threadId is required")
	}
	if _, ok := s.info(id); !ok {
		return unknownThread(id)
	}
	return nil
}

func (s *server) open(ctx context.Context, id string) (*agent.Thread, error) {
	if err := s.requireThread(id); err != nil {
		return nil, err
	}
	thread, err := s.host.Resume(ctx, id)
	if err != nil {
		return nil, hostError(err, id, "")
	}
	return thread, nil
}

func (s *server) watched(ctx context.Context, id string) (*agent.Thread, error) {
	thread, err := s.open(ctx, id)
	if err != nil {
		return nil, err
	}
	_, _, err = s.watch(ctx, thread, (*tracker).replayLive)
	if err == nil {
		s.setActiveThread(id)
	}
	return thread, err
}

func (s *server) session(thread *agent.Thread, snap snapshot) (rpc.ThreadStartResponse, error) {
	info, ok := s.info(thread.ID())
	if !ok {
		return rpc.ThreadStartResponse{}, unknownThread(thread.ID())
	}
	current, err := thread.Settings()
	if err != nil {
		return rpc.ThreadStartResponse{}, hostError(err, thread.ID(), "")
	}
	effective := current.Sandbox
	if resolved, resolveErr := thread.EffectiveSandbox(); resolveErr == nil {
		effective = resolved
	}
	var compiled *runner.CompiledPolicy
	var effectiveInfo *rpc.EffectiveSandbox
	if policy, compileErr := thread.CompiledSandbox(); compileErr == nil {
		compiled = &policy
		effectiveInfo = effectiveSandboxOf(policy)
	}
	cause, choice, err := thread.SandboxFallback()
	if err != nil {
		return rpc.ThreadStartResponse{}, hostError(err, thread.ID(), "")
	}
	return rpc.ThreadStartResponse{
		ApprovalPolicy: policyName(string(current.Approval)), ApprovalsReviewer: "user",
		Cwd: snap.created.Cwd, Model: current.Model, ModelProvider: provider(current.Model),
		Sandbox:          sandboxPolicyFromMode(effective, compiled),
		EffectiveSandbox: effectiveInfo,
		ReasoningEffort:  cmp.Or(effortName(current.Effort), effortName(s.host.Config().Reasoning)),
		TurnEffort:       snap.turnEffort,
		TurnEffortAuto:   snap.autoEffort,
		TokenUsage:       snap.usage,
		SandboxFallback:  sandboxFallbackOf(cause, choice),
		Thread:           s.threadObject(info, threadStatus(thread), snap.turns),
	}, nil
}

func sandboxFallbackOf(cause, choice string) *rpc.SandboxFallback {
	if cause == "" {
		return nil
	}
	fallback := rpc.SandboxFallback{Cause: cause}
	if choice != "" {
		fallback.Choice = &choice
	}
	return &fallback
}

func (s *server) threadStart(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadStartParams
	if err := decodeParams(params, threadStartMember(&p)); err != nil {
		return nil, err
	}
	spec, err := s.spec(p)
	if err != nil {
		return nil, err
	}
	if err = s.refuseUnsupportedEffort(ctx, spec.Model, string(spec.Effort)); err != nil {
		return nil, err
	}
	slot, err := s.reserveSubscription()
	if err != nil {
		return nil, err
	}
	defer s.releaseSubscription(slot)
	thread, err := s.host.Start(ctx, spec)
	if err != nil {
		return nil, invalidRequest(err.Error())
	}
	if s.opts.OnThreadStarted != nil {
		s.opts.OnThreadStarted(ctx, thread)
	}
	return s.announce(ctx, thread, slot)
}

func (s *server) spec(p rpc.ThreadStartParams) (agent.ThreadSpec, error) {
	approval, err := approvalMode(p.ApprovalPolicy)
	if err != nil {
		return agent.ThreadSpec{}, err
	}
	sandbox, err := sandboxMode(p.Sandbox)
	if err != nil {
		return agent.ThreadSpec{}, err
	}
	var effort config.Reasoning
	if p.Config != nil {
		if effort, err = effortMode(p.Config.ModelReasoningEffort); err != nil {
			return agent.ThreadSpec{}, err
		}
	}
	cwd := cmp.Or(p.Cwd, s.host.Config().Cwd)
	if cwd != "" {
		if cwd, err = filepath.Abs(cwd); err != nil {
			return agent.ThreadSpec{}, invalidParams("cwd: " + err.Error())
		}
	}
	current := s.host.Config()
	return agent.ThreadSpec{
		Cwd: cwd, Model: qualifiedModel(p.Model, p.ModelProvider, current.Model),
		Approval: cmp.Or(approval, current.Approval), Sandbox: cmp.Or(sandbox, current.Sandbox.Mode),
		Effort: effort, GateCommand: p.Gate,
	}, nil
}

func qualifiedModel(model, modelProvider, current string) string {
	if model == "" {
		return current
	}
	if strings.Contains(model, "/") {
		return model
	}
	name := cmp.Or(modelProvider, provider(current))
	if name == "" {
		return model
	}
	return name + "/" + model
}

func (s *server) announce(ctx context.Context, thread *agent.Thread, slot *subscriptionReservation) (jsontext.Value, error) {
	snap, err := s.attach(ctx, thread, s.announceReplay(), slot)
	if err != nil {
		return nil, err
	}
	s.setActiveThread(thread.ID())
	response, err := s.session(thread, snap)
	if err != nil {
		return nil, err
	}
	s.send("thread/started", rpc.ThreadStartedNotification{Thread: response.Thread})
	return rpc.Marshal(response)
}

func threadStartMember(p *rpc.ThreadStartParams) rpc.MemberFunc {
	return func(name string, d *jsontext.Decoder) error {
		if name == "approvalPolicy" {
			v, err := readApprovalPolicy(d)
			p.ApprovalPolicy = v
			return err
		}
		if name == "config" {
			return rpc.ReadMembers(d, p.ConfigMember)
		}
		var target *string
		switch name {
		case "model":
			target = &p.Model
		case "sandbox":
			target = &p.Sandbox
		case "cwd":
			target = &p.Cwd
		case "gate":
			target = &p.Gate
		case "modelProvider":
			target = &p.ModelProvider
		default:
			return d.SkipValue()
		}
		v, err := rpc.ReadString(d)
		*target = v
		return err
	}
}

func stringMembers(fields map[string]*string) rpc.MemberFunc {
	return func(name string, d *jsontext.Decoder) error {
		target, ok := fields[name]
		if !ok {
			return d.SkipValue()
		}
		v, err := rpc.ReadString(d)
		*target = v
		return err
	}
}

func (s *server) threadResume(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadResumeParams
	if err := decodeParams(params, p.Member); err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	snap, err := s.attach(ctx, thread, resumeReplay(p), nil)
	if err != nil {
		return nil, err
	}
	s.setActiveThread(thread.ID())
	response, err := s.session(thread, snap)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(response)
}

func resumeReplay(p rpc.ThreadResumeParams) replayer {
	if p.ExcludeTurns {
		return (*tracker).replayLive
	}
	return (*tracker).replayAll
}

func (s *server) threadList(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadListParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var err error
		switch name {
		case "cursor":
			p.Cursor, err = rpc.ReadString(d)
		case "limit":
			if null, nullErr := consumeNull(d); null || nullErr != nil {
				p.Limit, p.HasLimit = 0, false
				return nullErr
			}
			p.Limit, err = rpc.ReadInt(d)
			p.HasLimit = err == nil
		case "archived":
			p.Archived, err = rpc.ReadBool(d)
		default:
			err = d.SkipValue()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.listThreads(p)
}

func (s *server) listThreads(p rpc.ThreadListParams) (jsontext.Value, error) {
	infos := slices.DeleteFunc(s.host.AllThreads(), func(info agent.ThreadInfo) bool { return info.Archived != p.Archived })
	slices.SortStableFunc(infos, func(a, b agent.ThreadInfo) int { return b.Updated.Compare(a.Updated) })
	start, err := cursorOffset(p.Cursor)
	if err != nil {
		return nil, err
	}
	start = min(start, len(infos))
	if p.Limit < 0 {
		return nil, invalidParams("invalid limit " + strconv.Itoa(p.Limit))
	}
	limit := p.Limit
	if !p.HasLimit {
		limit = defaultListLimit
	}
	end := cappedEnd(start, limit, len(infos))
	response := rpc.ThreadListResponse{Data: make([]rpc.Thread, 0, end-start)}
	for _, info := range infos[start:end] {
		response.Data = append(response.Data, s.threadObject(info, s.listedStatus(info), nil))
	}
	if end < len(infos) {
		response.NextCursor = strconv.Itoa(end)
	}
	return rpc.Marshal(response)
}

func cappedEnd(start, limit, total int) int {
	if limit > total-start {
		return total
	}
	return start + limit
}

func cursorOffset(cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(cursor)
	if err != nil || offset < 0 {
		return 0, invalidParams("invalid cursor " + cursor)
	}
	return offset, nil
}

func (s *server) listedStatus(info agent.ThreadInfo) rpc.ThreadStatus {
	if info.Damaged {
		return rpc.ThreadStatus{Type: "systemError"}
	}
	s.mu.Lock()
	w, ok := s.watches[info.ID]
	s.mu.Unlock()
	if ok {
		return threadStatus(w.thread)
	}
	return rpc.ThreadStatus{Type: "notLoaded"}
}

func threadEffectiveSandbox(thread *agent.Thread) *rpc.EffectiveSandbox {
	if thread == nil {
		return nil
	}
	policy, err := thread.CompiledSandbox()
	if err != nil {
		return nil
	}
	return effectiveSandboxOf(policy)
}

func (s *server) threadRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadReadParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if name == "includeTurns" {
			v, err := rpc.ReadBool(d)
			p.IncludeTurns = v
			return err
		}
		return rpc.ThreadIDMember(&p.ThreadID)(name, d)
	})
	if err != nil {
		return nil, err
	}
	info, ok := s.info(p.ThreadID)
	if !ok {
		return nil, unknownThread(p.ThreadID)
	}
	if !p.IncludeTurns {
		return rpc.Marshal(rpc.ThreadReadResponse{
			Thread:           s.threadObject(info, s.listedStatus(info), nil),
			EffectiveSandbox: threadEffectiveSandbox(s.watchedThread(p.ThreadID)),
		})
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	snap, err := s.snapshot(thread, (*tracker).replayAll)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(rpc.ThreadReadResponse{
		Thread:           s.threadObject(info, threadStatus(thread), snap.turns),
		EffectiveSandbox: threadEffectiveSandbox(thread),
	})
}

func (s *server) threadNameSet(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadNameSetParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "name": &p.Name})); err != nil {
		return nil, err
	}
	if err := (textinput.Field{Name: "name"}).Check(p.Name); err != nil {
		return nil, invalidParams(err.Error())
	}
	thread, err := s.watched(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if err := thread.SetName(ctx, p.Name); err != nil {
		return nil, invalidParams(err.Error())
	}
	return emptyObject(), nil
}

func (s *server) threadArchive(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	if _, err := s.setArchived(ctx, params, s.archive, "thread/archived"); err != nil {
		return nil, err
	}
	return emptyObject(), nil
}

func (s *server) archive(ctx context.Context, id string) error {
	if err := s.host.Archive(ctx, id); err != nil {
		return err
	}
	before := s.opts.BeforeArchive
	if before == nil {
		return nil
	}
	hookErr := before(ctx, id)
	if hookErr == nil {
		return nil
	}
	if undoErr := s.host.Unarchive(ctx, id); undoErr != nil {
		return fmt.Errorf("archive hook: %w", errors.Join(hookErr, fmt.Errorf("restore thread: %w", undoErr)))
	}
	return fmt.Errorf("archive hook: %w", hookErr)
}

func (s *server) threadUnarchive(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	info, err := s.setArchived(ctx, params, s.host.Unarchive, "thread/unarchived")
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(rpc.ThreadReadResponse{Thread: s.threadObject(info, s.listedStatus(info), nil)})
}

func (s *server) setArchived(ctx context.Context, params jsontext.Value, apply func(context.Context, string) error, method string) (agent.ThreadInfo, error) {
	var id string
	if err := decodeParams(params, rpc.ThreadIDMember(&id)); err != nil {
		return agent.ThreadInfo{}, err
	}
	if _, ok := s.info(id); !ok {
		return agent.ThreadInfo{}, unknownThread(id)
	}
	if err := apply(ctx, id); err != nil {
		return agent.ThreadInfo{}, hostError(err, id, "")
	}
	if !s.watching(id) {
		s.send(method, rpc.ThreadRevertedNotification{ThreadID: id})
	}
	info, _ := s.info(id)
	return info, nil
}

func (s *server) threadCompact(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var id string
	if err := decodeParams(params, rpc.ThreadIDMember(&id)); err != nil {
		return nil, err
	}
	thread, err := s.watched(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := thread.Compact(ctx); err != nil {
		return nil, hostError(err, id, "")
	}
	return emptyObject(), nil
}

func (s *server) threadRevert(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadRevertParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "beforeTurnId": &p.BeforeTurnID})); err != nil {
		return nil, err
	}
	thread, err := s.watched(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if err := thread.Revert(ctx, p.BeforeTurnID); err != nil {
		return nil, hostError(err, p.ThreadID, p.BeforeTurnID)
	}
	info, _ := s.info(p.ThreadID)
	return rpc.Marshal(rpc.ThreadReadResponse{Thread: s.threadObject(info, threadStatus(thread), nil)})
}

func (s *server) threadFork(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadForkParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "lastTurnId": &p.LastTurnID})); err != nil {
		return nil, err
	}
	thread, err := s.watched(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	slot, err := s.reserveSubscription()
	if err != nil {
		return nil, err
	}
	defer s.releaseSubscription(slot)
	fork, err := thread.Fork(ctx, p.LastTurnID)
	if err != nil {
		return nil, hostError(err, p.ThreadID, p.LastTurnID)
	}
	return s.announce(ctx, fork, slot)
}

func (s *server) threadTree(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var id string
	if err := decodeParams(params, rpc.ThreadIDMember(&id)); err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, id)
	if err != nil {
		return nil, err
	}
	nodes, err := thread.Tree()
	if err != nil {
		return nil, hostError(err, id, "")
	}
	response := rpc.ThreadTreeResponse{Turns: make([]rpc.TreeTurn, 0, len(nodes))}
	for _, node := range nodes {
		response.Turns = append(response.Turns, rpc.TreeTurn{TurnID: node.TurnID, ParentTurnID: node.ParentTurnID, Preview: node.Preview, Active: node.Active})
	}
	return rpc.Marshal(response)
}

func (s *server) leafSet(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadLeafSetParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "turnId": &p.TurnID})); err != nil {
		return nil, err
	}
	thread, err := s.watched(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if err := thread.SetLeaf(ctx, p.TurnID); err != nil {
		return nil, hostError(err, p.ThreadID, p.TurnID)
	}
	return emptyObject(), nil
}
