package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/rules"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/shellargs"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	declineNoClient = "declined: no client could approve this call"
	taskLimit       = 2000
	summaryLimit    = 200
)

type gateCall struct {
	call          event.ToolCall
	args          jsontext.Value
	class         tool.Class
	network       bool
	command       string
	escalate      bool
	justification string
	paths         []string
	files         []tool.FileChange
	outside       []string
	requestID     string
}

type verdict struct {
	allow       bool
	decision    string
	by          string
	reason      string
	scores      map[string]float64
	unsandboxed bool
	cancel      bool
	meta        jsontext.Value
}

func accept(by string) verdict {
	return verdict{allow: true, decision: "accept", by: by, reason: "allowed"}
}

func decline(by, reason string) verdict { return verdict{decision: "decline", by: by, reason: reason} }

func (w *worker) gate(ctx context.Context, gc gateCall) (verdict, error) {
	requestID := gc.requestID
	if requestID == "" {
		requestID = newID("req-")
		requested := event.ApprovalRequested{RequestID: requestID, CallID: gc.call.ID, Summary: summary(gc), Class: classString(gc.class)}
		if prefix, ok := grantPrefixFor(gc); ok {
			requested.GrantPrefix = prefix
		}
		if _, err := w.t.appendEvents(ctx, requested); err != nil {
			return verdict{}, err
		}
	}
	v := w.decide(ctx, gc, requestID)
	return w.gateCommit(ctx, requestID, v)
}

func summary(gc gateCall) string {
	switch {
	case gc.call.Name == "ask":
		return "ask"
	case gc.class == tool.ClassExec && gc.command != "":
		return truncate(gc.command, summaryLimit)
	case len(gc.paths) > 0:
		return truncate(gc.call.Name+" "+strings.Join(gc.paths, ", "), summaryLimit)
	default:
		return truncate(gc.call.Name+" "+string(gc.args), summaryLimit)
	}
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}

func staticRemoteRule(gc gateCall) (verdict, bool) {
	for _, value := range remoteStrings(string(gc.args)) {
		if name, part, ok := rules.CheckRemoteValue(value); ok {
			return decline("rule:"+name, "declined by rule "+name+": "+part), true
		}
	}
	return verdict{}, false
}

func remoteStrings(raw string) []string {
	decoder := jsontext.NewDecoder(strings.NewReader(raw))
	var out []string
	walkJSON(decoder, &out)
	return out
}

func walkJSON(decoder *jsontext.Decoder, out *[]string) {
	switch decoder.PeekKind() {
	case jsontext.KindBeginArray:
		walkJSONArray(decoder, out)
	case jsontext.KindBeginObject:
		walkJSONObject(decoder, out)
	case jsontext.KindString:
		if token, err := decoder.ReadToken(); err == nil {
			*out = append(*out, token.String())
		}
	case jsontext.KindNull, jsontext.KindFalse, jsontext.KindTrue, jsontext.KindNumber,
		jsontext.KindEndObject, jsontext.KindEndArray, jsontext.KindInvalid:
		_ = decoder.SkipValue()
	}
}

func walkJSONArray(decoder *jsontext.Decoder, out *[]string) {
	if _, err := decoder.ReadToken(); err != nil {
		return
	}
	for decoder.PeekKind() != jsontext.KindEndArray && decoder.PeekKind() != jsontext.KindInvalid {
		walkJSON(decoder, out)
	}
	_, _ = decoder.ReadToken()
}

func walkJSONObject(decoder *jsontext.Decoder, out *[]string) {
	if _, err := decoder.ReadToken(); err != nil {
		return
	}
	for decoder.PeekKind() != jsontext.KindEndObject && decoder.PeekKind() != jsontext.KindInvalid {
		if _, err := decoder.ReadToken(); err != nil {
			return
		}
		walkJSON(decoder, out)
	}
	_, _ = decoder.ReadToken()
}

func (w *worker) action(gc gateCall) Action {
	a := Action{Thread: w.t.id, Class: gc.class, Sandboxed: w.sandboxed(gc)}
	mask := func(text string) string {
		if text == "" || a.maskFailed {
			return ""
		}
		masked, err := w.t.host.mask(text)
		a.maskFailed = err != nil
		return masked
	}
	a.Tool = mask(gc.call.Name)
	a.Project = mask(w.t.created.Cwd)
	a.Task = truncate(mask(w.lastTaskText()), taskLimit)
	a.Justification = mask(gc.justification)
	for _, path := range gc.paths {
		a.Paths = append(a.Paths, mask(path))
	}
	a.maskCommands(gc, mask)
	return a
}

func (a *Action) maskCommands(gc gateCall, mask func(string) string) {
	switch gc.class {
	case tool.ClassExec:
		a.maskExec(gc.command, mask)
	case tool.ClassRemote:
		decoded, ok := MaskJSONStrings(gc.args, mask)
		if !ok {
			a.maskFailed = true
			return
		}
		raw := string(gc.args)
		args := a.maskWhole(raw, decoded, mask)
		a.Text = a.maskWhole(gc.call.Name+" "+raw, a.Tool+" "+args, mask)
		a.Commands = []string{a.Text}
	case tool.ClassEdit:
		for _, path := range gc.outside {
			a.Commands = append(a.Commands, mask("write "+mask(path)))
		}
	case tool.ClassRead, tool.ClassAgent, tool.ClassScript:
	}
}

func (a *Action) maskWhole(original, parts string, mask func(string) string) string {
	whole := mask(original)
	if parts == original || parts == whole {
		return whole
	}
	if whole != original {
		a.maskFailed = true
		return ""
	}
	return mask(parts)
}

func (a *Action) maskExec(command string, mask func(string) string) {
	a.Text = mask(command)
	a.Commands = shellargs.Split(command)
	for i, part := range a.Commands {
		a.Commands[i] = mask(part)
		if a.Text != command && !strings.Contains(a.Text, a.Commands[i]) {
			a.maskFailed = true
			a.Commands = nil
			return
		}
	}
}

func MaskJSONStrings(args jsontext.Value, mask func(string) string) (string, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(args))
	var out []byte
	var copied int64
	for decoder.InputOffset() == 0 || decoder.StackDepth() > 0 {
		start := decoder.InputOffset()
		token, err := decoder.ReadToken()
		if err != nil {
			return "", false
		}
		if token.Kind() != jsontext.KindString {
			continue
		}
		value := token.String()
		masked := mask(value)
		if masked == value {
			continue
		}
		end := decoder.InputOffset()
		quote := bytes.IndexByte(args[start:end], '"')
		out = append(out, args[copied:start+int64(quote)]...)
		out, err = jsontext.AppendQuote(out, masked)
		if err != nil {
			return "", false
		}
		copied = end
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return "", false
	}
	if copied == 0 {
		return string(args), true
	}
	return string(append(out, args[copied:]...)), true
}

func (w *worker) sandboxed(gc gateCall) bool {
	return !gc.escalate && w.settings.Sandbox != config.SandboxOff && w.t.SandboxCapabilities().Available && w.sandboxChoice() != event.SandboxChoiceDangerous
}

func (w *worker) task() string {
	return truncate(w.lastTaskText(), taskLimit)
}

func (w *worker) lastTaskText() string {
	v, err := w.t.view(context.Background())
	if err != nil {
		return ""
	}
	path := v.contextPath()
	for _, item := range slices.Backward(path) {
		message, ok := item.Event.(event.UserMessage)
		if !ok {
			continue
		}
		text, err := w.t.host.loadText(message.Text, message.TextBlob)
		if err != nil {
			w.t.host.log.Warn("agent: load task text", "thread", w.t.id, "error", err)
			return ""
		}
		return text
	}
	return ""
}

func (w *worker) human(ctx context.Context, gc gateCall, requestID string) verdict {
	return w.gateHuman(ctx, gc, requestID)
}

func (w *worker) humanSkippingGrants(ctx context.Context, gc gateCall, requestID string) verdict {
	return w.gateHumanSkippingGrants(ctx, gc, requestID)
}

func (w *worker) approvalPrompt(gc gateCall, requestID string) (ApprovalPrompt, bool) {
	prompt := ApprovalPrompt{
		RequestID: requestID, CallID: gc.call.ID, Tool: gc.call.Name, Class: gc.class, Summary: summary(gc), Paths: gc.paths,
		Reason: gc.justification,
	}
	prompt.Summary = withRunContext(prompt.Summary, gc, w.t.created.Cwd)
	if gc.class == tool.ClassExec {
		prompt.Command = gc.command
		prompt.Commands = shellargs.Split(gc.command)
		prompt.Escalated = gc.escalate
	}
	if gc.class != tool.ClassEdit {
		return prompt, true
	}
	files, err := w.approvalFiles(gc.files)
	if err != nil {
		return prompt, false
	}
	prompt.Files = files
	return prompt, true
}

func awaitReply(ctx context.Context, replies <-chan Reply) verdict {
	select {
	case reply := <-replies:
		if ctx.Err() != nil {
			return verdict{decision: "cancel", by: "user", reason: interruptedReason}
		}
		return replyVerdict(reply)
	case <-ctx.Done():
		return verdict{decision: "cancel", by: "user", reason: interruptedReason}
	}
}

func (a *actor) offerApproval(prompt ApprovalPrompt, replies chan Reply) bool {
	if a.closing {
		return false
	}
	a.approvals[prompt.RequestID] = newPendingApproval(replies)
	a.publish(Update{Kind: UpdateApproval, Thread: a.t.id, Approval: prompt})
	return len(a.subs) > 0
}

func (t *Thread) forwardApproval(prompt ApprovalPrompt, replies chan Reply) (reached, linked bool) {
	parent, open := t.host.loadedThread(t.created.Parent)
	if !open || t.created.Advisor != "" {
		return false, false
	}
	reached, err := ask(context.Background(), parent, func(a *actor) bool {
		if prompt.Resolved {
			delete(a.approvals, prompt.RequestID)
			a.publish(Update{Kind: UpdateApproval, Thread: t.id, Approval: prompt})
			return false
		}
		if len(a.subs) > 0 {
			a.approvals[prompt.RequestID] = newPendingApproval(replies)
		}
		a.publish(Update{Kind: UpdateApproval, Thread: t.id, Approval: prompt})
		kept := len(a.subs) > 0
		if !kept {
			delete(a.approvals, prompt.RequestID)
		}
		return kept
	})
	return err == nil && reached, true
}

func replyVerdict(reply Reply) verdict {
	switch reply {
	case ReplyAccept:
		return accept("user")
	case ReplyAcceptSession:
		return verdict{allow: true, decision: "accept_session", by: "user", reason: "allowed for this thread"}
	case ReplyCancel:
		return verdict{decision: "cancel", by: "user", reason: cancelledReason, cancel: true}
	case ReplyDecline:
		return decline("user", "declined by user")
	}
	return decline("user", "declined by user")
}

func (w *worker) matchingGrant(gc gateCall) string {
	v, err := w.t.view(context.Background())
	if err != nil {
		return ""
	}
	if gc.class != tool.ClassExec {
		key := "tool:" + gc.call.Name
		if _, ok := v.state.Grants[key]; ok {
			return key
		}
		return ""
	}
	for key := range v.state.Grants {
		if strings.HasPrefix(key, "tool:") {
			continue
		}
		prefix, escalated := splitGrantKey(key)
		if escalated != gc.escalate {
			continue
		}
		if rules.MatchesGrant(gc.command, prefix) {
			return prefix
		}
	}
	return ""
}

const grantEscalatedSuffix = "\x00escalate"

func splitGrantKey(key string) (string, bool) {
	if prefix, ok := strings.CutSuffix(key, grantEscalatedSuffix); ok {
		return prefix, true
	}
	return key, false
}

func withRunContext(summary string, gc gateCall, cwd string) string {
	if gc.class == tool.ClassExec && gc.escalate {
		summary += " [unsandboxed]"
	}
	if cwd != "" {
		summary += " [cwd " + cwd + "]"
	}
	return summary
}

func grantPrefixFor(gc gateCall) (string, bool) {
	if gc.class != tool.ClassExec || gc.command == "" {
		return "", false
	}
	prefix, ok := rules.GrantPrefix(gc.command)
	if !ok {
		return "", false
	}
	if gc.escalate {
		prefix += grantEscalatedSuffix
	}
	return prefix, true
}

func (w *worker) outsideRoots(paths []string) []string {
	var granted []string
	if v, err := w.t.view(context.Background()); err == nil {
		granted = v.state.SandboxRoots
	}
	return w.t.host.outsideRoots(w.t.created.Cwd, granted, paths)
}

func (h *Host) outsideRoots(cwd string, extraRoots, paths []string) []string {
	roots := h.resolvedWritableRoots(cwd, extraRoots)
	var outside []string
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if !insideRoots(roots, resolveExisting(filepath.Clean(path))) {
			outside = append(outside, path)
		}
	}
	return outside
}

func (h *Host) resolvedWritableRoots(cwd string, extraRoots []string) []string {
	cfg := h.Config()
	allExtra := mergedExtraRoots(cfg.Sandbox.WritableRoots, extraRoots, nil)
	if compiled, err := runner.CompilePolicy(runner.PolicyInput{
		Mode:       runner.SandboxWorkspaceWrite,
		Profile:    runner.ProfileWorkspace,
		Cwd:        cwd,
		ExtraRoots: allExtra,
	}); err == nil {
		return compiled.WritableRoots
	}
	roots := []string{resolveExisting(cwd)}
	for _, root := range allExtra {
		if root == "" {
			continue
		}
		if !filepath.IsAbs(root) {
			root = filepath.Join(cwd, root)
		}
		roots = append(roots, resolveExisting(filepath.Clean(root)))
	}
	return roots
}

func insideRoots(roots []string, path string) bool {
	for _, root := range roots {
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

func resolveExisting(path string) string {
	suffix := ""
	for current := path; ; current = filepath.Dir(current) {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(real, suffix)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		suffix = filepath.Join(filepath.Base(current), suffix)
	}
}
