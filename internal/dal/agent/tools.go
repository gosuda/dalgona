package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
	"github.com/gosuda/dalgona/internal/dal/tool/webfetch"
)

const (
	loopGuardLimit    = 4
	loopGuardMessage  = "repeated call: this exact call already ran 4 times; change approach"
	stagnationLimit   = 3
	stagnationMessage = "stagnation circuit breaker: this tool failed 3 consecutive times with the same error; change approach"
	skipInterrupted   = "the turn was interrupted"
	skipRestarted     = "the host restarted before this call ran"
	steerDeclineNote  = "declined: interrupted by user steer"
)

var instructionsPath = regexp.MustCompile(`<instructions path="([^"]*)">`)

type prepared struct {
	call       event.ToolCall
	tool       tool.Tool
	class      tool.Class
	args       jsontext.Value
	repairs    int
	plan       *tool.Plan
	files      []event.FileChange
	verdict    verdict
	evidence   snapshot.Evidence
	invocation string
	claim      *invocationClaim
	execID     string
	execOutput *outputTee
}

func (p *prepared) processID() string {
	if p.execID != "" {
		return p.execID
	}
	return url.PathEscape(p.call.ID)
}

func (p *prepared) toolCall() tool.Call {
	return tool.Call{ID: p.processID(), Name: p.call.Name, Args: p.args}
}

func (p *prepared) discardPlan() {
	plan := p.plan
	p.plan = nil
	if plan != nil && plan.Discard != nil {
		plan.Discard()
	}
}

func classString(class tool.Class) string {
	switch class {
	case tool.ClassRead:
		return "read"
	case tool.ClassEdit:
		return "edit"
	case tool.ClassExec:
		return "exec"
	case tool.ClassAgent:
		return "agent"
	case tool.ClassScript:
		return "script"
	case tool.ClassRemote:
		return "remote"
	}
	return "read"
}

func (w *worker) runCalls(ctx context.Context, calls []event.ToolCall) error {
	for i := 0; i < len(calls); {
		if ctx.Err() != nil {
			return w.skip(ctx, calls[i:], skipInterrupted)
		}
		steered, err := w.checkSteer(ctx)
		if err != nil {
			return err
		}
		if steered {
			return w.declineCalls(ctx, calls[i:], verdict{decision: "decline", by: "user", reason: steerDeclineNote})
		}
		batch := w.parallelRun(calls[i:])
		if batch > 1 {
			if err := w.runBatch(ctx, calls[i:i+batch]); err != nil {
				return err
			}
			i += batch
			continue
		}
		if err := w.runCall(ctx, calls[i], ""); err != nil {
			return err
		}
		i++
	}
	return nil
}

func (w *worker) checkSteer(ctx context.Context) (bool, error) {
	if w.steerBaseline == 0 || w.turnID == "" {
		return false, nil
	}
	steered, err := ask(context.WithoutCancel(ctx), w.t, func(a *actor) bool {
		return a.hasSteerSince(w.turnID, w.steerBaseline)
	})
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, err
	}
	return steered, nil
}

func (a *actor) hasSteerSince(turnID string, head uint64) bool {
	for _, item := range a.records[min(head, a.head()):] {
		if msg, ok := item.Event.(event.UserMessage); ok && msg.TurnID == turnID && msg.Kind == string(InputSteer) {
			return true
		}
	}
	return false
}

func (w *worker) parallelRun(calls []event.ToolCall) int {
	if len(calls) == 0 {
		return 0
	}
	first, ok := w.tools.byName[calls[0].Name]
	if !ok || !canBatchTool(first) {
		return 0
	}
	class := first.Class()
	count := 0
	for _, call := range calls {
		item, ok := w.tools.byName[call.Name]
		if !ok || item.Class() != class || !canBatchTool(item) {
			break
		}
		count++
	}
	return count
}

func canBatchTool(item tool.Tool) bool {
	if item.Spec().Serial {
		return false
	}
	if _, editor := item.(tool.Editor); editor {
		return false
	}
	class := item.Class()
	return class == tool.ClassRead || class == tool.ClassAgent
}

func (w *worker) skip(ctx context.Context, calls []event.ToolCall, reason string) error {
	events := make([]event.Event, 0, len(calls))
	for _, call := range calls {
		output, err := w.t.host.mask("skipped: " + reason)
		if err != nil {
			return err
		}
		events = append(events, event.ToolCompleted{CallID: call.ID, Output: output, Recovered: "skipped"})
	}
	_, err := w.t.appendEvents(context.WithoutCancel(ctx), events...)
	return err
}

func (w *worker) runCall(ctx context.Context, call event.ToolCall, requestID string) error {
	p, err := w.prepare(ctx, call, requestID)
	if err != nil || p == nil {
		return err
	}
	completed, err := w.execute(ctx, p)
	if err != nil {
		p.discardPlan()
		w.invalidateFiles(p)
		return err
	}
	head, err := w.t.appendEvents(context.WithoutCancel(ctx), completed)
	if err != nil {
		w.invalidateFiles(p)
		return err
	}
	w.deliver(completed, head)
	w.startReview(ctx, p, completed)
	return nil
}

func (w *worker) invalidateFiles(p *prepared) {
	for _, file := range p.files {
		w.t.snapshots.Invalidate(file.Path)
	}
}

func (w *worker) runBatch(ctx context.Context, calls []event.ToolCall) error {
	ready, err := w.prepareBatch(ctx, calls)
	if err != nil {
		return err
	}
	results := make([]event.ToolCompleted, len(ready))
	errs := make([]error, len(ready))
	var group sync.WaitGroup
	for i, p := range ready {
		group.Go(func() { results[i], errs[i] = w.execute(ctx, p) })
	}
	group.Wait()
	discardFailed(ready, errs)
	appendErr := w.appendResults(ctx, results)
	for i, p := range ready {
		if appendErr != nil || errs[i] != nil {
			w.invalidateFiles(p)
		}
	}
	if appendErr != nil {
		return appendErr
	}
	return errors.Join(errs...)
}

func (w *worker) prepareBatch(ctx context.Context, calls []event.ToolCall) ([]*prepared, error) {
	ready := make([]*prepared, 0, len(calls))
	complete := false
	defer func() {
		if complete {
			return
		}
		for _, p := range ready {
			p.discardPlan()
		}
	}()
	for i, call := range calls {
		stop, err := w.stopBatchBefore(ctx, calls[i:])
		if err != nil {
			return nil, err
		}
		if stop {
			break
		}
		p, err := w.prepare(ctx, call, "")
		if err != nil {
			return nil, err
		}
		if p != nil {
			ready = append(ready, p)
		}
	}
	complete = true
	return ready, nil
}

func (w *worker) stopBatchBefore(ctx context.Context, rest []event.ToolCall) (bool, error) {
	if ctx.Err() != nil {
		if err := w.skip(ctx, rest, skipInterrupted); err != nil {
			return false, err
		}
		return false, context.Cause(ctx)
	}
	steered, err := w.checkSteer(ctx)
	if err != nil {
		return false, err
	}
	if steered {
		if err := w.declineCalls(ctx, rest, verdict{decision: "decline", by: "user", reason: steerDeclineNote}); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func discardFailed(ready []*prepared, errs []error) {
	for i, err := range errs {
		if err != nil {
			ready[i].discardPlan()
		}
	}
}

func (w *worker) appendResults(ctx context.Context, results []event.ToolCompleted) error {
	kept := make([]event.ToolCompleted, 0, len(results))
	events := make([]event.Event, 0, len(results))
	for _, completed := range results {
		if completed.CallID == "" {
			continue
		}
		kept = append(kept, completed)
		events = append(events, completed)
	}
	if len(events) == 0 {
		return nil
	}
	head, err := w.t.appendEvents(context.WithoutCancel(ctx), events...)
	if err == nil {
		w.deliverAll(kept, head)
	}
	return err
}

func (w *worker) prepare(ctx context.Context, call event.ToolCall, requestID string) (*prepared, error) {
	by := "mode:" + string(w.settings.Approval)
	item, ok := w.tools.byName[call.Name]
	if !ok {
		return nil, w.declineCall(ctx, call, requestID, decline(by, "Tool "+call.Name+" not found"))
	}
	if err := w.t.ext.Direct(call.Name); err != nil {
		return nil, w.declineCall(ctx, call, requestID, decline(by, err.Error()))
	}
	raw, err := w.t.host.loadRaw(call.Args, call.ArgsBlob)
	if err != nil {
		return nil, err
	}
	if call.Name == "post" {
		if reason := postArgsDeclineReason(raw); reason != "" {
			return nil, w.declineCall(ctx, call, requestID, decline(by, reason))
		}
	}
	args, repairs, fail := repairArgs(item.Spec(), raw)
	if fail != "" {
		return nil, w.declineCall(ctx, call, requestID, decline(by, "invalid arguments for "+call.Name+": "+fail))
	}
	guardReason, err := w.loopGuardReason(ctx, call.Name, args)
	if err != nil {
		return nil, err
	}
	if guardReason != "" {
		return nil, w.declineCall(ctx, call, requestID, decline("rule:loop-guard", guardReason))
	}
	p := &prepared{call: call, tool: item, class: item.Class(), args: args, repairs: repairs}
	return w.admit(ctx, p, requestID)
}

func (w *worker) loopGuardReason(ctx context.Context, name string, args jsontext.Value) (string, error) {
	aborted, err := w.sandboxDenialRetryAborted(ctx, name, args)
	if err != nil {
		return "", err
	}
	if aborted {
		return sandboxRetryAbortMessage, nil
	}
	repeated, err := w.repeated(ctx, name, args)
	if err != nil {
		return "", err
	}
	if repeated {
		return loopGuardMessage, nil
	}
	stagnated, err := w.stagnated(ctx, name)
	if err != nil {
		return "", err
	}
	if stagnated {
		return stagnationMessage, nil
	}
	return "", nil
}

func (w *worker) admit(ctx context.Context, p *prepared, requestID string) (*prepared, error) {
	expired, err := w.claimInvocation(ctx, p)
	if err != nil {
		return nil, err
	}
	if expired {
		return nil, w.declineCall(ctx, p.call, requestID, expiredRefusal(p.claim.profile))
	}
	gc, err := w.gateCall(ctx, p, requestID)
	if err != nil {
		return nil, w.failBeforeRun(ctx, p, requestID, err)
	}
	v, err := w.gate(ctx, gc)
	if err != nil {
		p.discardPlan()
		return nil, err
	}
	if v.cancel {
		_, _ = ask(context.Background(), w.t, func(a *actor) struct{} {
			a.interrupt()
			return struct{}{}
		})
	}
	if !v.allow {
		p.discardPlan()
		output, maskErr := w.t.host.mask(v.reason)
		if maskErr != nil {
			return nil, maskErr
		}
		completed := event.ToolCompleted{CallID: p.call.ID, Output: output, Recovered: "none", Meta: refusalMeta(p.tool, declineOutcome(v))}
		_, err = w.t.appendEvents(context.WithoutCancel(ctx), completed)
		return nil, err
	}
	p.verdict = v
	if err := w.start(ctx, p); err != nil {
		p.discardPlan()
		return nil, err
	}
	return p, nil
}

func (w *worker) gateCall(ctx context.Context, p *prepared, requestID string) (gateCall, error) {
	gc := gateCall{call: p.call, args: p.args, class: p.class, network: p.tool.Spec().Network, requestID: requestID}
	if p.class == tool.ClassExec {
		fields, err := readArgFields(p.args)
		if err != nil {
			return gc, fmt.Errorf("invalid arguments for %s: %w", p.call.Name, err)
		}
		gc.command, gc.escalate, gc.justification = fields.command, fields.escalate, fields.justification
	}
	editor, ok := p.tool.(tool.Editor)
	if !ok {
		return gc, nil
	}
	env, err := w.envFor(ctx, p)
	if err != nil {
		return gc, err
	}
	plan, err := editor.Plan(ctx, p.toolCall(), env)
	if err != nil {
		return gc, err
	}
	p.plan = &plan
	gc.files = plan.Files
	for _, file := range plan.Files {
		gc.paths = append(gc.paths, file.Path)
	}
	gc.outside = w.outsideRoots(gc.paths)
	return gc, nil
}

func (w *worker) declineCalls(ctx context.Context, calls []event.ToolCall, v verdict) error {
	if len(calls) == 0 {
		return nil
	}
	v = normalizeDeclineVerdict(v, w.settings.Approval)
	masked, err := w.t.host.mask(v.reason)
	if err != nil {
		return err
	}
	events := make([]event.Event, 0, len(calls)*3)
	for _, call := range calls {
		if call.ID == "" {
			return errors.New("agent: decline call requires call_id")
		}
		requestID := newID("req-")
		events = append(events,
			event.ApprovalRequested{
				RequestID: requestID,
				CallID:    call.ID,
				Summary:   truncate(cmp.Or(call.Name, call.ID), summaryLimit),
				Class:     w.callClass(call.Name),
			},
			event.ApprovalResolved{RequestID: requestID, Decision: v.decision, By: v.by, Reason: masked},
			event.ToolCompleted{CallID: call.ID, Output: masked, Recovered: "none", Meta: v.meta},
		)
	}
	_, err = w.t.appendEvents(context.WithoutCancel(ctx), events...)
	return err
}

func (w *worker) declineCall(ctx context.Context, call event.ToolCall, requestID string, v verdict) error {
	if call.ID == "" {
		return errors.New("agent: decline call requires call_id")
	}
	if requestID == "" {
		return w.declineCalls(ctx, []event.ToolCall{call}, v)
	}
	v = normalizeDeclineVerdict(v, w.settings.Approval)
	masked, err := w.t.host.mask(v.reason)
	if err != nil {
		return err
	}
	events := []event.Event{
		event.ApprovalResolved{RequestID: requestID, Decision: v.decision, By: v.by, Reason: masked},
		event.ToolCompleted{CallID: call.ID, Output: masked, Recovered: "none", Meta: v.meta},
	}
	_, err = w.t.appendEvents(context.WithoutCancel(ctx), events...)
	return err
}

func normalizeDeclineVerdict(v verdict, approval config.Approval) verdict {
	if v.decision != "cancel" {
		v.decision = "decline"
	}
	if v.by == "" {
		if approval != "" {
			v.by = "mode:" + string(approval)
		} else {
			v.by = "user"
		}
	}
	if v.reason == "" {
		v.reason = "declined"
	}
	return v
}

func (w *worker) callClass(name string) string {
	if w.tools == nil {
		return ""
	}
	if item, ok := w.tools.byName[name]; ok {
		return classString(item.Class())
	}
	return ""
}

func (w *worker) failBeforeRun(ctx context.Context, p *prepared, requestID string, cause error) error {
	p.discardPlan()
	refusal := decline("mode:"+string(w.settings.Approval), cause.Error())
	refusal.meta = planRefusalMeta(cause)
	return w.declineCall(ctx, p.call, requestID, refusal)
}

func planRefusalMeta(cause error) jsontext.Value {
	var refused *tool.OutcomeError
	if !errors.As(cause, &refused) {
		return nil
	}
	return outcomeMeta(refused.Outcome)
}

func (w *worker) readOnlyRefusal(class tool.Class, spec tool.Spec) (verdict, bool) {
	if !w.t.created.ReadOnly || (class == tool.ClassRead && !spec.Network) {
		return verdict{}, false
	}
	return decline("read-only", "read-only thread refused "+spec.Name), true
}

func declineOutcome(v verdict) tool.Outcome {
	if v.decision == "cancel" {
		return tool.Outcome{Status: tool.StatusInterrupted, Commit: tool.CommitNone, Reason: tool.ReasonInterrupted}
	}
	return tool.Outcome{Status: tool.StatusRejected, Commit: tool.CommitNone, Reason: tool.ReasonPermissionDenied, Class: tool.ErrClassBlocked}
}

func refusalMeta(item tool.Tool, result tool.Outcome) jsontext.Value {
	profile, ok := profileOf(item)
	if !ok {
		return nil
	}
	result.Style, result.Version = profile.Style, profile.Version
	return outcomeMeta(result)
}

func profileOf(item tool.Tool) (tool.Profile, bool) {
	profiled, ok := item.(tool.Profiled)
	if !ok {
		return tool.Profile{}, false
	}
	return profiled.Profile()
}

func outcomeMeta(outcome tool.Outcome) jsontext.Value {
	meta, err := outcome.Meta(false)
	if err != nil {
		return nil
	}
	return meta
}

func (w *worker) start(ctx context.Context, p *prepared) error {
	var files []tool.FileChange
	if p.plan != nil {
		files = p.plan.Files
	}
	started, err := w.started(p, files)
	if err != nil {
		return err
	}
	invocation, err := w.invocationStarted(p)
	if err != nil {
		return err
	}
	records := []event.Event{started}
	if invocation.Identity != "" {
		records = append(records, invocation)
	}
	if _, err = w.t.appendEvents(ctx, records...); err != nil {
		return err
	}
	p.files = started.Files
	p.invocation = invocation.Identity
	return nil
}

func (h *Host) maskedBlob(data []byte) (*event.BlobRef, error) {
	masked := data
	if h.cfg.Auth != nil {
		text, err := h.cfg.Auth.MaskWithError(string(data))
		if err != nil {
			return nil, fmt.Errorf("agent: secret masking failed: %w", err)
		}
		masked = []byte(text)
	}
	sha, err := h.journal.PutBlob(masked)
	if err != nil {
		return nil, fmt.Errorf("agent: store blob: %w", err)
	}
	return &event.BlobRef{Blob: sha, Bytes: int64(len(masked))}, nil
}

func (w *worker) maskStartedArgs(p *prepared) (jsontext.Value, error) {
	if p.call.Name != "post" {
		return p.args, nil
	}
	return maskPostText(p.args, w.t.host.mask)
}

func (w *worker) startedFileChange(file tool.FileChange) (event.FileChange, error) {
	change := event.FileChange{Path: file.Path, PreSHA: file.PreSHA, PostSHA: file.PostSHA}
	if file.PreSHA != "" {
		ref, err := w.t.host.maskedBlob(file.Pre)
		if err != nil {
			return event.FileChange{}, fmt.Errorf("agent: pre-image of %s: %w", file.Path, err)
		}
		change.PreBlob = ref
	}
	if file.PostSHA != "" {
		ref, err := w.t.host.maskedBlob(file.Post)
		if err != nil {
			return event.FileChange{}, fmt.Errorf("agent: post-image of %s: %w", file.Path, err)
		}
		change.PostBlob = ref
	}
	return change, nil
}

func (w *worker) started(p *prepared, files []tool.FileChange) (event.ToolStarted, error) {
	args, err := w.maskStartedArgs(p)
	if err != nil {
		return event.ToolStarted{}, err
	}
	var fields argFields
	if p.class == tool.ClassExec {
		if fields, err = readArgFields(args); err != nil {
			return event.ToolStarted{}, fmt.Errorf("invalid arguments for %s: %w", p.call.Name, err)
		}
	}
	args, blob, err := w.t.host.rawPayload(args)
	if err != nil {
		return event.ToolStarted{}, err
	}
	started := event.ToolStarted{
		CallID: p.call.ID, TurnID: w.turnID, Tool: p.call.Name, Args: args, ArgsBlob: blob,
		Class: classString(p.class), Repairs: p.repairs,
		Command: event.CutText(fields.command, event.MaxCommandBytes), Cwd: event.CutText(fields.cwd, event.MaxCommandBytes),
	}
	for _, file := range files {
		change, err := w.startedFileChange(file)
		if err != nil {
			return event.ToolStarted{}, err
		}
		started.Files = append(started.Files, change)
	}
	return started, nil
}

func repairArgs(spec tool.Spec, raw jsontext.Value) (jsontext.Value, int, string) {
	if spec.Freeform || len(spec.Schema) == 0 || spec.Name == asktool.Name {
		return raw, 0, ""
	}
	repaired, count, err := tool.Repair(spec.Schema, raw)
	if err != nil {
		return raw, 0, err.Error()
	}
	return repaired, count, ""
}

var postArgFields = map[string]bool{"to": true, "text": true, "reply_to": true}

func postArgsDeclineReason(raw jsontext.Value) string {
	kind, bad := postArgsKind(raw)
	if bad || kind != '{' {
		return "post: invalid arguments"
	}
	if field, ok := unknownPostField(raw); ok {
		return fmt.Sprintf("post: unknown field %q", field)
	}
	return ""
}

func unknownPostField(raw jsontext.Value) (string, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil || start.Kind() != '{' {
		return "", false
	}
	for decoder.PeekKind() != '}' {
		name, err := decoder.ReadToken()
		if err != nil {
			return "", false
		}
		if !postArgFields[name.String()] {
			return name.String(), true
		}
		if err := decoder.SkipValue(); err != nil {
			return "", false
		}
	}
	return "", false
}

func postArgsKind(raw jsontext.Value) (jsontext.Kind, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	tok, err := decoder.ReadToken()
	if err != nil {
		return 0, true
	}
	return tok.Kind(), false
}

func maskPostText(args jsontext.Value, mask func(string) (string, error)) (jsontext.Value, error) {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return nil, errors.New("post: masking failed")
	}
	rawText, ok := fields["text"]
	if !ok {
		return args, nil
	}
	var text string
	if err := json.Unmarshal([]byte(rawText), &text); err != nil {
		return nil, errors.New("post: masking failed")
	}
	masked, err := mask(text)
	if err != nil {
		return nil, errors.New("post: masking failed")
	}
	encoded, err := json.Marshal(masked)
	if err != nil {
		return nil, errors.New("post: masking failed")
	}
	fields["text"] = jsontext.Value(encoded)
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, errors.New("post: masking failed")
	}
	return jsontext.Value(out), nil
}

func (w *worker) execute(ctx context.Context, p *prepared) (event.ToolCompleted, error) {
	result, err := w.invoke(ctx, p)
	completed, err := w.completion(ctx, p, result, err)
	if err != nil {
		return completed, err
	}
	w.notifyToolResult(ctx, p, completed)
	if p.invocation == "" {
		return completed, nil
	}
	settled := event.HashlineInvocationSettled{
		Identity: p.invocation, OK: completed.OK, Output: completed.Output, Spill: completed.Spill, Meta: completed.Meta,
	}
	if _, err = w.t.appendEvents(context.WithoutCancel(ctx), settled); err != nil {
		return event.ToolCompleted{}, err
	}
	return completed, nil
}

func (w *worker) dispatch(ctx context.Context, p *prepared) (tool.Result, error) {
	if p.plan == nil {
		return w.run(ctx, p)
	}
	result, err := p.plan.Apply(ctx)
	if err != nil {
		p.discardPlan()
	}
	return result, err
}

func (w *worker) run(ctx context.Context, p *prepared) (tool.Result, error) {
	env, err := w.envFor(ctx, p)
	if err != nil {
		return tool.Result{}, err
	}
	if p.class != tool.ClassExec {
		return p.tool.Run(withWorker(ctx, w), p.toolCall(), env)
	}
	return w.runExec(ctx, p, env)
}

func (w *worker) runExec(ctx context.Context, p *prepared, env tool.Env) (tool.Result, error) {
	if !p.verdict.unsandboxed {
		if err := w.t.checkSandboxAvailability(w.settings); err != nil {
			return tool.Result{}, err
		}
	}
	tee := w.t.teeOutput(env.Runner, p.processID(), p.call.ID)
	env.Runner = tee
	result, err := p.tool.Run(withWorker(ctx, w), p.toolCall(), env)
	if err == nil && !result.OK {
		recovered, retryTee, retryErr := w.recoverExecDenial(ctx, p, env, result)
		if retryTee != nil {
			tee = retryTee
			result, err = recovered, retryErr
		} else if retryErr != nil {
			err = retryErr
		}
	}
	if w.t.host.cfg.Auth == nil {
		tee.flush()
	} else {
		tee.deferMasked()
		p.execOutput = tee
	}
	return result, err
}

func toolNeedsSandbox(class tool.Class, name string) bool {
	return class == tool.ClassExec || name == "search" || name == "web_fetch"
}

func (w *worker) baseEnv(sandbox runner.Sandbox) tool.Env {
	return tool.Env{
		Runner: w.t.runner, Cwd: w.t.created.Cwd, Home: w.t.host.Config().Home,
		Sandbox: sandbox, Masker: w.t.host.masker(), Snapshots: w.t.snapshots,
	}
}

func (w *worker) env(v verdict) (tool.Env, error) {
	compiled, err := w.compileWorkerSandbox(v, nil)
	if err != nil {
		return tool.Env{}, err
	}
	return w.baseEnv(compiled.Sandbox()), nil
}

func (w *worker) envFor(ctx context.Context, p *prepared) (tool.Env, error) {
	var (
		env tool.Env
		err error
	)
	if toolNeedsSandbox(p.class, p.call.Name) {
		env, err = w.env(p.verdict)
		if err != nil {
			return tool.Env{}, err
		}
	} else {
		env = w.baseEnv(runner.Sandbox{Mode: runner.SandboxOff})
	}
	if !p.evidence.Bounded() {
		evidence, err := w.evidenceFor(ctx, p.call.ID)
		if err != nil {
			return tool.Env{}, err
		}
		p.evidence = evidence
	}
	env.Evidence = p.evidence
	return env, nil
}

func (w *worker) evidenceFor(ctx context.Context, callID string) (snapshot.Evidence, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return snapshot.Evidence{}, err
	}
	return snapshot.Evidence{Consumer: snapshot.ConsumerModel, Cutoff: cutoffOf(v, callID)}, nil
}

func cutoffOf(v view, callID string) uint64 {
	for _, item := range slices.Backward(v.records) {
		switch value := item.Event.(type) {
		case event.AssistantMessage:
			if slices.ContainsFunc(value.ToolCalls, func(c event.ToolCall) bool { return c.ID == callID }) {
				return value.ContextSeq
			}
		case event.ToolCompleted:
			if value.CallID == callID {
				return v.head()
			}
		case event.TurnStarted:
			return v.head()
		}
	}
	return v.head()
}

func (w *worker) deliver(completed event.ToolCompleted, seq uint64) {
	for _, ref := range deliveredRefs(completed.Output) {
		if _, restored := w.t.restoredRefs[ref]; !restored {
			w.t.snapshots.Bind(ref, snapshot.ConsumerModel, seq)
		}
	}
}

func (w *worker) deliverAll(results []event.ToolCompleted, head uint64) {
	first := head - uint64(len(results)) + 1
	for i, completed := range results {
		w.deliver(completed, first+uint64(i))
	}
}

func deliveredRefs(output string) []string {
	var refs []string
	for line := range strings.Lines(output) {
		if ref, ok := headerRef(strings.TrimRight(line, "\r\n")); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

func headerRef(line string) (string, bool) {
	body, ok := strings.CutPrefix(line, "[")
	if !ok {
		return "", false
	}
	body, ok = strings.CutSuffix(body, "]")
	if !ok {
		return "", false
	}
	_, ref, found := strings.CutLast(body, "@")
	return ref, found && snapshot.ValidRef(ref)
}

func (w *worker) completion(ctx context.Context, p *prepared, result tool.Result, runErr error) (event.ToolCompleted, error) {
	ok := result.OK && runErr == nil
	text, spill, err := w.completionOutput(ctx, p, result, runErr)
	if err != nil {
		return event.ToolCompleted{}, err
	}
	if err = w.storeSnapshots(result.Meta); err != nil {
		return event.ToolCompleted{}, err
	}
	meta, err := w.maskToolMeta(result.Meta)
	if err != nil {
		return event.ToolCompleted{}, err
	}
	if p.execOutput != nil && result.Path != "" && spill == nil {
		p.execOutput.deliverMaskedCompletion(text)
	}
	return event.ToolCompleted{
		CallID: p.call.ID, OK: ok, Output: text, Spill: spill, ExitCode: result.ExitCode, Recovered: "none", Meta: meta,
		Failure: string(result.Failure),
	}, nil
}

func (w *worker) completionOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if p.class == tool.ClassExec {
		return w.completeExecOutput(ctx, p, result, runErr)
	}
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) completeExecOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if result.Path == "" {
		return w.completeUnstoredExecOutput(ctx, p, result, runErr)
	}
	run := runOutput{id: p.processID(), path: result.Path, observed: result.ObservedOutputBytes}
	source, err := w.execOutputPages(ctx, run)
	if err != nil {
		return "", nil, err
	}
	return w.completeStoredExecOutput(ctx, p, result, source, runErr)
}

func (w *worker) completeUnstoredExecOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if result.OutputTruncated || result.ObservedOutputBytes > event.MaxInlineBytes {
		return "", nil, fmt.Errorf("agent: incomplete exec output: observed %d bytes: %w", result.ObservedOutputBytes, io.ErrUnexpectedEOF)
	}
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) completeStoredExecOutput(ctx context.Context, p *prepared, result tool.Result, source spillPages, runErr error) (string, *event.Spill, error) {
	hint := sandboxDenialHint(result.Meta)
	if source.size > event.MaxInlineBytes {
		return w.publishRunSpill(ctx, source, result.Path, runErr, hint)
	}
	if !result.OutputTruncated && source.size == result.ObservedOutputBytes && int64(len(result.Output)) == result.ObservedOutputBytes {
		return w.projectResult(ctx, p, result, runErr)
	}
	inline, err := source.inline(ctx, result.Path)
	if err != nil {
		return "", nil, err
	}
	result.Output = appendDenialHint(inline, hint)
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) projectResult(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	output := string(result.Output)
	if result.OK && runErr == nil && p.call.Name == "read" {
		output += w.nestedInstructions(ctx, p.args)
	}
	if runErr != nil {
		output = joinError(output, runErr.Error())
	}
	masked, err := w.t.host.mask(output)
	if err != nil {
		return "", nil, err
	}
	return w.project(p.tool.Spec().Keep, masked)
}

func joinError(output, message string) string {
	if output == "" {
		return message
	}
	return output + "\n" + message
}

func (w *worker) project(keep tool.Keep, masked string) (string, *event.Spill, error) {
	if len(masked) <= event.MaxInlineBytes {
		return masked, nil, nil
	}
	spill, err := w.spillBlob(masked)
	if err != nil {
		return "", nil, err
	}
	text, _ := tool.Project([]byte(masked), keep, spill.Path)
	return fitTail(text, event.MaxProjectionBytes), spill, nil
}

func (w *worker) spillBlob(masked string) (*event.Spill, error) {
	sha, err := w.t.host.journal.PutBlob([]byte(masked))
	if err != nil {
		return nil, fmt.Errorf("agent: spill tool output: %w", err)
	}
	return &event.Spill{Path: "blobs/" + sha, Bytes: int64(len(masked)), SHA256: sha}, nil
}

func fitTail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	tail := text[len(text)-limit:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

func (w *worker) storeSnapshots(meta jsontext.Value) error {
	refs, err := metaRefs(meta)
	if err != nil {
		return fmt.Errorf("agent: tool metadata: %w", err)
	}
	mapping := make(map[string]string)
	for _, ref := range refs {
		entry, err := w.t.snapshots.Get(ref)
		if err != nil {
			w.t.host.log.Warn("agent: tool metadata names an unknown snapshot", "thread", w.t.id, "ref", ref, "error", err)
			continue
		}
		masked := entry.Data
		if w.t.host.cfg.Auth != nil {
			text, maskErr := w.t.host.cfg.Auth.MaskWithError(string(entry.Data))
			if maskErr != nil {
				return fmt.Errorf("agent: secret masking failed: %w", maskErr)
			}
			masked = []byte(text)
		}
		sha, err := w.t.host.journal.PutBlob(masked)
		if err != nil {
			return fmt.Errorf("agent: store read snapshot %s: %w", ref, err)
		}
		if sha != entry.Blob {
			mapping[entry.Blob] = sha
		}
	}
	if len(mapping) == 0 {
		return nil
	}
	rewritten := rewriteSnapshotBlobs(meta, mapping)
	copy(meta, rewritten)
	return nil
}

func rewriteSnapshotBlobs(meta jsontext.Value, mapping map[string]string) jsontext.Value {
	out := []byte(meta)
	for old, updated := range mapping {
		oldNeedle := []byte(`"blob":"` + old + `"`)
		newRepl := []byte(`"blob":"` + updated + `"`)
		out = bytes.ReplaceAll(out, oldNeedle, newRepl)
	}
	return jsontext.Value(out)
}

func metaRefs(meta jsontext.Value) ([]string, error) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil
	}
	var refs []string
	decoder := jsontext.NewDecoder(bytes.NewReader(trimmed))
	err := model.ReadObjectFields(decoder, func(name string) error {
		switch name {
		case "ref":
			ref, err := model.ReadString(decoder)
			refs = append(refs, ref)
			return err
		case "captures":
			return model.ReadArrayItems(decoder, func(int) error {
				return readCaptureRef(decoder, &refs)
			})
		default:
			return decoder.SkipValue()
		}
	})
	return refs, err
}

func readCaptureRef(decoder *jsontext.Decoder, refs *[]string) error {
	return model.ReadObjectFields(decoder, func(name string) error {
		if name != "ref" {
			return decoder.SkipValue()
		}
		ref, err := model.ReadString(decoder)
		*refs = append(*refs, ref)
		return err
	})
}

func (w *worker) nestedInstructions(ctx context.Context, args jsontext.Value) string {
	if w.t.created.UntrustedWorkspace {
		return ""
	}
	fields, err := readArgFields(args)
	if err != nil || fields.path == "" {
		return ""
	}
	seen, err := w.seenInstructions(ctx)
	if err != nil {
		w.t.host.log.Warn("agent: nested instructions", "thread", w.t.id, "error", err)
		return ""
	}
	text, _ := prompt.Nested(w.t.created.Cwd, fields.path, seen)
	if text == "" {
		return ""
	}
	return "\n\n" + text
}

func (w *worker) seenInstructions(ctx context.Context) (map[string]bool, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return nil, err
	}
	kept, _ := afterCompaction(event.ActivePath(v.records))
	seen := make(map[string]bool)
	for _, item := range kept {
		completed, ok := item.Event.(event.ToolCompleted)
		if !ok {
			continue
		}
		for _, match := range instructionsPath.FindAllStringSubmatch(completed.Output, -1) {
			seen[html.UnescapeString(match[1])] = true
		}
	}
	return seen, nil
}

func (w *worker) repeated(ctx context.Context, name string, args jsontext.Value) (bool, error) {
	if isExecPoll(name, args) {
		return false, nil
	}
	v, err := w.t.view(ctx)
	if err != nil {
		return false, err
	}
	return w.repeatedInPath(event.ActivePath(v.records), name, args)
}

func (w *worker) repeatedInPath(path []event.Seqd, name string, args jsontext.Value) (bool, error) {
	scan := guardScan{key: callKey(name, args), ok: make(map[string]struct{})}
	for i := len(path) - 1; i >= 0 && scan.count < loopGuardLimit; i-- {
		switch value := path[i].Event.(type) {
		case event.UserMessage:
			return false, nil
		case event.ToolCompleted:
			scan.observeCompleted(value)
		case event.ToolStarted:
			startedArgs, err := w.t.host.loadRaw(value.Args, value.ArgsBlob)
			if err != nil {
				return false, err
			}
			if scan.observeStarted(value, startedArgs) {
				return false, nil
			}
		}
	}
	return scan.exceeded(), nil
}

func isExecPoll(name string, args jsontext.Value) bool {
	if name != "exec" {
		return false
	}
	fields, err := readArgFields(args)
	return err == nil && fields.action == "poll"
}

type guardScan struct {
	key   string
	count int
	ok    map[string]struct{}
}

func (s *guardScan) observeCompleted(completed event.ToolCompleted) {
	if completed.OK {
		s.ok[completed.CallID] = struct{}{}
	}
}

func (s *guardScan) observeStarted(start event.ToolStarted, args jsontext.Value) bool {
	if callKey(start.Tool, args) == s.key {
		s.count++
		return false
	}
	if start.Class != classString(tool.ClassEdit) && start.Class != classString(tool.ClassExec) {
		return false
	}
	if _, good := s.ok[start.CallID]; !good {
		return false
	}
	return true
}

func (s *guardScan) exceeded() bool {
	return s.count >= loopGuardLimit
}

func (w *worker) stagnated(ctx context.Context, name string) (bool, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return false, err
	}
	return toolStagnated(event.ActivePath(v.records), name), nil
}

type stagnationScan struct {
	name      string
	wantSig   string
	streak    int
	completed map[string]event.ToolCompleted
}

func toolStagnated(path []event.Seqd, name string) bool {
	scan := stagnationScan{name: name, completed: make(map[string]event.ToolCompleted)}
	for i := len(path) - 1; i >= 0; i-- {
		stop, tripped := scan.observe(path[i].Event)
		if tripped {
			return true
		}
		if stop {
			return false
		}
	}
	return false
}

func (s *stagnationScan) observe(item event.Event) (bool, bool) {
	switch value := item.(type) {
	case event.UserMessage:
		return true, false
	case event.ToolCompleted:
		s.completed[value.CallID] = value
		return false, false
	case event.ToolStarted:
		return s.observeStarted(value)
	default:
		return false, false
	}
}

func (s *stagnationScan) observeStarted(start event.ToolStarted) (bool, bool) {
	done, ok := s.completed[start.CallID]
	if !ok {
		return false, false
	}
	if done.OK {
		return start.Tool == s.name || start.Class == classString(tool.ClassEdit) || start.Class == classString(tool.ClassExec), false
	}
	if start.Tool != s.name {
		return false, false
	}
	sig := normalizeErrorSignature(done.Output)
	if sig == "" || (s.wantSig != "" && sig != s.wantSig) {
		return true, false
	}
	s.wantSig = sig
	s.streak++
	return false, s.streak >= stagnationLimit
}

func callKey(name string, args jsontext.Value) string {
	canonical := jsontext.Value(bytes.Clone(args))
	if err := canonical.Canonicalize(); err != nil {
		return name + "\x00" + string(args)
	}
	return name + "\x00" + string(canonical)
}

type argFields struct {
	command       string
	cwd           string
	justification string
	path          string
	action        string
	escalate      bool
}

func readArgFields(args jsontext.Value) (argFields, error) {
	var out argFields
	decoder := jsontext.NewDecoder(bytes.NewReader(args))
	err := model.ReadObjectFields(decoder, func(name string) error {
		var err error
		switch name {
		case "command":
			out.command, err = model.ReadString(decoder)
		case "cwd":
			out.cwd, err = model.ReadString(decoder)
		case "justification":
			out.justification, err = model.ReadString(decoder)
		case "path":
			out.path, err = model.ReadString(decoder)
		case "action":
			out.action, err = model.ReadString(decoder)
		case "escalate":
			out.escalate, err = model.ReadBool(decoder)
		default:
			err = decoder.SkipValue()
		}
		return err
	})
	return out, err
}

func (h *Host) mask(text string) (string, error) {
	if h.cfg.Auth == nil {
		return text, nil
	}
	masked, err := h.cfg.Auth.MaskWithError(text)
	if err != nil {
		return "", fmt.Errorf("agent: secret masking failed: %w", err)
	}
	return masked, nil
}

type identityMasker struct{}

func (identityMasker) Mask(text string) string   { return text }
func (identityMasker) Unmask(text string) string { return text }

func (identityMasker) UnmaskStrict(text string) (string, error) { return text, nil }

func (h *Host) masker() tool.Masker {
	if h.cfg.Auth == nil {
		return identityMasker{}
	}
	return h.cfg.Auth
}

func (t *Thread) registerBuiltinTools(tools []tool.Tool) []tool.Tool {
	present := make(map[string]struct{}, len(tools))
	for _, item := range tools {
		present[item.Spec().Name] = struct{}{}
	}
	builtins := []tool.Tool{recallBlockTool{thread: t}}
	if !t.created.ReadOnly && !t.created.DisableThreadSearch {
		builtins = append(builtins, threadSearchTool{host: t.host})
	}
	builtins = append(builtins, webfetch.NewSearch())
	for _, item := range builtins {
		if _, ok := present[item.Spec().Name]; !ok {
			tools = append(tools, item)
		}
	}
	return tools
}
