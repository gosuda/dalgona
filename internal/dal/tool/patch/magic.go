package patch

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	magicMaxTurns             = 12
	magicApplyTimeout         = 120 * time.Second
	magicDefaultContextWindow = 128000
	magicMaxContextShare      = 0.5
	magicCharsPerToken        = 3.0
)

var (
	magicRefusalRE = regexp.MustCompile(`(?i)^CANNOT:\s*(.*)`)
	magicDoneRE    = regexp.MustCompile(`(?i)^DONE[.!]?$`)
)

type magicWindowProvider interface {
	ContextWindow(ctx context.Context, threadModel string) int
}

type magicTarget struct {
	before []byte
	doc    document
	exists bool
	mode   fs.FileMode
}

type magicSession struct {
	completer    MagicCompleter
	threadModel  string
	workdir      string
	masker       tool.Masker
	path         string
	change       string
	exists       bool
	before       []byte
	doc          document
	rawContent   string
	baseContent  string
	baseChange   string
	beforeParses bool
}

type magicViewState struct {
	session           *magicSession
	working           string
	rawWorking        []byte
	rawDesynced       bool
	applied           []appliedReplace
	acted             bool
	failedReplacement bool
	lastFeedback      string
	attempts          map[string]string
	succeeded         map[string]bool
	messages          []model.Message
}

func (e Editor) stageMagic(ctx context.Context, edits []edit, env tool.Env) (stagedBatch, error) {
	if e.magic == nil {
		return stagedBatch{}, reasoned(tool.ReasonObservationUnavailable, errors.New("patch: magic edit_style requires a configured MagicCompleter"))
	}
	if env.Runner == nil {
		return stagedBatch{}, errors.New("patch: runner is required")
	}
	groups, err := checkedGroups(ctx, env, edits)
	if err != nil {
		return stagedBatch{}, err
	}
	applyCtx, cancel := context.WithTimeout(ctx, magicApplyTimeout)
	defer cancel()
	viewLimit := magicViewLimit(applyCtx, e.magic, e.threadModel)
	files, err := e.stageMagicGroups(applyCtx, ctx, groups, env, viewLimit)
	if err != nil {
		return stagedBatch{}, err
	}
	return finishBatch(e.style, env, files)
}

func (e Editor) stageMagicGroups(applyCtx, parentCtx context.Context, groups []fileGroup, env tool.Env, viewLimit int) ([]*stagedFile, error) {
	files := make([]*stagedFile, 0, len(groups))
	stagedBytes := 0
	for _, group := range groups {
		file, err := e.stageMagicGroup(applyCtx, parentCtx, group, env, viewLimit)
		if err != nil {
			closeFiles(files)
			return nil, err
		}
		if file == nil {
			continue
		}
		stagedBytes += len(file.before) + len(file.after)
		if err = checkStagedBytes(stagedBytes); err != nil {
			file.closePins()
			closeFiles(files)
			return nil, err
		}
		if file.pin, err = pinVerifiedComponents(env, group.display, group.absolute); err != nil {
			file.closePins()
			closeFiles(files)
			return nil, err
		}
		files = append(files, file)
	}
	return files, nil
}

func (e Editor) stageMagicGroup(applyCtx, parentCtx context.Context, group fileGroup, env tool.Env, viewLimit int) (*stagedFile, error) {
	target, err := readMagicTarget(applyCtx, env, group)
	if err != nil {
		return nil, err
	}
	change := joinMagicEdits(group.edits)
	sess, err := e.newMagicSession(applyCtx, env, group.display, change, target)
	if err != nil {
		return nil, err
	}
	after, err := sess.run(applyCtx, parentCtx, viewLimit)
	if err != nil {
		return nil, err
	}
	if len(after) > magicMaxDraftBytes {
		return nil, reasoned(tool.ReasonResourceLimit, fmt.Errorf("patch: %s exceeds 16 MiB after edit", group.display))
	}
	if target.exists && bytes.Equal(target.before, after) {
		return nil, nil
	}
	return &stagedFile{
		path:     group.display,
		absolute: group.absolute,
		before:   target.before,
		after:    after,
		exists:   target.exists,
		mode:     target.mode,
		sound:    false,
	}, nil
}

func readMagicTarget(ctx context.Context, env tool.Env, group fileGroup) (magicTarget, error) {
	info, err := env.Runner.Stat(ctx, group.absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return magicTarget{exists: false, mode: 0o644}, nil
	}
	if err != nil {
		return magicTarget{}, unreadable(group.display, err)
	}
	if !info.Mode.IsRegular() {
		return magicTarget{}, reasoned(tool.ReasonInvalidShape, fmt.Errorf("patch: %s is not a regular file", group.display))
	}
	before, err := env.Runner.ReadFile(ctx, group.absolute)
	if err != nil {
		return magicTarget{}, unreadable(group.display, err)
	}
	doc, err := decodeDocument(group.display, before)
	if err != nil {
		return magicTarget{}, err
	}
	return magicTarget{before: before, doc: doc, exists: true, mode: info.Mode.Perm()}, nil
}

func joinMagicEdits(edits []edit) string {
	parts := make([]string, 0, len(edits))
	for _, item := range edits {
		if trimmed := strings.TrimSpace(item.body); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, "\n\n")
}

func magicViewLimit(ctx context.Context, completer MagicCompleter, threadModel string) int {
	window := magicDefaultContextWindow
	if wp, ok := completer.(magicWindowProvider); ok {
		if reported := wp.ContextWindow(ctx, threadModel); reported > 0 {
			window = reported
		}
	}
	return int(float64(window) * magicMaxContextShare * magicCharsPerToken)
}

func (e Editor) newMagicSession(ctx context.Context, env tool.Env, path, change string, target magicTarget) (*magicSession, error) {
	rawContent := string(target.doc.view)
	baseContent := rawContent
	baseChange := change
	if env.Masker != nil {
		baseContent = env.Masker.Mask(rawContent)
		baseChange = env.Masker.Mask(change)
	}
	beforeParses := true
	if target.exists {
		_, clean, err := syntaxParses(ctx, path, rawContent)
		if err != nil {
			return nil, err
		}
		beforeParses = clean
	}
	return &magicSession{
		completer:    e.magic,
		threadModel:  e.threadModel,
		workdir:      env.Cwd,
		masker:       env.Masker,
		path:         path,
		change:       change,
		exists:       target.exists,
		before:       target.before,
		doc:          target.doc,
		rawContent:   rawContent,
		baseContent:  baseContent,
		baseChange:   baseChange,
		beforeParses: beforeParses,
	}, nil
}

func (s *magicSession) run(applyCtx, parentCtx context.Context, viewLimit int) ([]byte, error) {
	views := magicFileViews(s.baseContent, s.baseChange, viewLimit)
	for viewIdx, view := range views {
		state := s.newViewState(view)
		after, widen, err := state.runTurns(applyCtx, parentCtx, viewIdx+1 < len(views))
		if widen {
			continue
		}
		return after, err
	}
	return nil, fmt.Errorf("patch: the change to %s could not be applied; the file is unchanged", s.path)
}

func (s *magicSession) newViewState(view magicFileView) *magicViewState {
	return &magicViewState{
		session:    s,
		working:    s.baseContent,
		rawWorking: bytes.Clone(s.before),
		attempts:   make(map[string]string),
		succeeded:  make(map[string]bool),
		messages: []model.Message{{
			Role: "user",
			Text: renderApplyRequest(s.path, s.baseChange, view, s.exists),
		}},
	}
}

type turnOutcome struct {
	after        []byte
	finished     bool
	widen        bool
	continueTurn bool
	err          error
	fb           applyFeedback
}

func (v *magicViewState) runTurns(applyCtx, parentCtx context.Context, canWiden bool) ([]byte, bool, error) {
	for turn := 1; turn <= magicMaxTurns; turn++ {
		resp, err := v.complete(applyCtx, parentCtx)
		if err != nil {
			return nil, false, err
		}
		out := v.handleResponse(applyCtx, turn, resp, canWiden)
		if out.widen {
			return nil, true, nil
		}
		if out.err != nil {
			return nil, false, out.err
		}
		if out.finished {
			return out.after, false, nil
		}
		if out.continueTurn {
			continue
		}
		correction := strings.TrimSpace(renderApplyFeedback(out.fb))
		if turn == magicMaxTurns || correction == v.lastFeedback {
			return nil, false, fmt.Errorf("patch: the change to %s did not finish; the file is unchanged. %s", v.session.path, correction)
		}
		v.lastFeedback = correction
		v.messages = append(v.messages, model.Message{Role: "user", Text: correction})
	}
	return nil, false, fmt.Errorf("patch: the change to %s did not finish within %d turns; the file is unchanged", v.session.path, magicMaxTurns)
}

func (v *magicViewState) complete(applyCtx, parentCtx context.Context) (MagicResponse, error) {
	req := model.Request{
		System:   magicApplySystemPrompt,
		Messages: v.messages,
		Tools:    magicApplyTools,
	}
	resp, err := v.session.completer.Complete(applyCtx, v.session.threadModel, v.session.workdir, req)
	if err == nil {
		return resp, nil
	}
	if parentCtx.Err() == nil && errors.Is(applyCtx.Err(), context.DeadlineExceeded) {
		return MagicResponse{}, reasoned(tool.ReasonInterrupted, fmt.Errorf("patch: magic edit timed out after 120s on %s; the file is unchanged: %w", v.session.path, err))
	}
	return MagicResponse{}, err
}

type resolvedTurn struct {
	reply     model.Message
	calls     []model.ToolCall
	text      string
	attempted bool
}

func (v *magicViewState) handleResponse(ctx context.Context, turn int, resp MagicResponse, canWiden bool) turnOutcome {
	if resp.StopReason == "length" {
		v.failedReplacement = true
		return turnOutcome{fb: applyFeedback{truncated: true}}
	}
	rt := resolveTurnCalls(turn, resp.Message)
	if len(rt.calls) > 0 {
		v.dispatchToolCalls(rt.reply, rt.calls)
		return turnOutcome{continueTurn: true}
	}
	if rt.attempted {
		v.messages = append(v.messages, rt.reply)
		return turnOutcome{fb: applyFeedback{callFormat: true}}
	}
	return v.handleTextReply(ctx, rt.reply, rt.text, canWiden)
}

func (v *magicViewState) handleTextReply(ctx context.Context, reply model.Message, text string, canWiden bool) turnOutcome {
	if m := magicRefusalRE.FindStringSubmatch(text); m != nil {
		return v.handleRefusalReply(m[1], canWiden)
	}
	if v.failedReplacement {
		v.messages = append(v.messages, reply)
		return turnOutcome{fb: applyFeedback{failed: true}}
	}
	if magicDoneRE.MatchString(text) && v.working != v.session.baseContent {
		return v.handleDoneReply(ctx, reply)
	}
	v.messages = append(v.messages, reply)
	return turnOutcome{}
}

func (v *magicViewState) handleRefusalReply(rawReason string, canWiden bool) turnOutcome {
	if !v.acted && canWiden {
		return turnOutcome{widen: true}
	}
	reason := strings.TrimSpace(rawReason)
	if reason == "" {
		reason = "no reason given"
	}
	return turnOutcome{err: reasoned(tool.ReasonInvalidShape, fmt.Errorf("patch: no change was made to %s: %s", v.session.path, reason))}
}

func (v *magicViewState) handleDoneReply(ctx context.Context, reply model.Message) turnOutcome {
	after, syntaxMsg, err := v.finishDraft(ctx)
	if err != nil {
		return turnOutcome{err: err}
	}
	if syntaxMsg == "" {
		return turnOutcome{after: after, finished: true}
	}
	v.messages = append(v.messages, reply)
	return turnOutcome{fb: applyFeedback{syntax: syntaxMsg}}
}

func resolveTurnCalls(turn int, msg model.Message) resolvedTurn {
	if len(msg.ToolCalls) > 0 {
		return resolvedTurn{reply: msg, calls: msg.ToolCalls}
	}
	text := strings.TrimSpace(msg.Text)
	written, attempted := parseWrittenToolCalls(text)
	if len(written) == 0 {
		return resolvedTurn{reply: msg, text: text, attempted: attempted}
	}
	calls := make([]model.ToolCall, len(written))
	for i, w := range written {
		calls[i] = model.ToolCall{
			ID:   fmt.Sprintf("written_%d_%d", turn, i),
			Name: w.name,
			Args: w.args,
		}
	}
	rebuilt := msg
	rebuilt.Text = ""
	rebuilt.ToolCalls = calls
	return resolvedTurn{reply: rebuilt, calls: calls}
}

func (v *magicViewState) dispatchToolCalls(reply model.Message, calls []model.ToolCall) {
	replyIdx := len(v.messages)
	v.messages = append(v.messages, reply)
	repairedCalls := slicesCloneCalls(calls)
	results := make([]model.ToolResult, 0, len(calls))
	repaired, replaced, failed := false, false, false
	for i, call := range calls {
		step := v.runSingleToolCall(call, &repairedCalls[i])
		repaired = repaired || step.repaired
		replaced = replaced || step.replaced
		failed = failed || step.failed
		results = append(results, step.result)
	}
	if repaired {
		updated := reply
		updated.ToolCalls = repairedCalls
		v.messages[replyIdx] = updated
	}
	v.messages = append(v.messages, model.Message{Role: "user", ToolResults: results})
	if replaced || failed {
		v.failedReplacement = failed
	}
	if replaced {
		v.lastFeedback = ""
	}
}

func slicesCloneCalls(calls []model.ToolCall) []model.ToolCall {
	out := make([]model.ToolCall, len(calls))
	copy(out, calls)
	return out
}

type callStep struct {
	result   model.ToolResult
	repaired bool
	replaced bool
	failed   bool
}

func (v *magicViewState) runSingleToolCall(call model.ToolCall, repairedCall *model.ToolCall) callStep {
	if isApplyToolName(call.Name) {
		v.acted = true
	}
	args, repaired, argErr := normalizeApplyArguments(call.Name, call.Args)
	if argErr != "" {
		return callStep{result: magicToolResult(call, argErr, true), failed: call.Name != "read" && call.Name != "search"}
	}
	if repaired {
		repairedCall.Args = args.repaired
	}
	res, replaced, failed := v.execOneCall(call, args)
	return callStep{result: res, repaired: repaired, replaced: replaced, failed: failed}
}

func (v *magicViewState) execOneCall(call model.ToolCall, args normalizedArgs) (model.ToolResult, bool, bool) {
	switch call.Name {
	case "replace":
		return v.execReplaceCall(call, args.replace)
	case "read":
		text, errMsg := readBufferLines(v.working, args.startLine, args.endLine)
		if errMsg != "" {
			return magicToolResult(call, errMsg, true), false, false
		}
		return magicToolResult(call, text, false), false, false
	case "search":
		text, errMsg := searchBuffer(v.working, args.query)
		if errMsg != "" {
			return magicToolResult(call, errMsg, true), false, false
		}
		return magicToolResult(call, text, false), false, false
	default:
		return magicToolResult(call, "Available tools: replace, read, search.", true), false, true
	}
}

func (v *magicViewState) execReplaceCall(call model.ToolCall, in replaceInput) (model.ToolResult, bool, bool) {
	key := replaceAttemptKey(in)
	if v.succeeded[key] {
		return magicToolResult(call, "This exact replace was already applied. Do not repeat it.", true), false, false
	}
	if prevErr, failedBefore := v.attempts[key]; failedBefore {
		return magicToolResult(call, "This exact replace already failed: "+prevErr, true), false, true
	}
	outcome, errMsg := applyReplace(v.working, in)
	if errMsg != "" {
		v.attempts[key] = errMsg
		return magicToolResult(call, errMsg, true), false, true
	}
	if v.exceedsEncodedLimit(outcome.content) {
		errMsg = "Replacement exceeds the 16 MiB draft limit."
		v.attempts[key] = errMsg
		return magicToolResult(call, errMsg, true), false, true
	}
	v.succeeded[key] = true
	v.working = outcome.content
	v.applied = append(v.applied, outcome.step)
	v.applyRawStep(outcome.step)
	return magicToolResult(call, outcome.message, false), true, false
}

func (v *magicViewState) exceedsEncodedLimit(working string) bool {
	text := working
	if v.session.masker != nil {
		if restored, err := v.session.masker.UnmaskStrict(working); err == nil {
			text = restored
		}
	}
	size := len(text)
	if v.session.doc.bom {
		size += 3
	}
	if v.session.doc.dominantCRLF {
		size += strings.Count(text, "\n")
	}
	return size > magicMaxDraftBytes
}

func (v *magicViewState) applyRawStep(step appliedReplace) {
	if v.rawDesynced {
		return
	}
	s := v.session
	unmasked, ok := unmaskAppliedStep(step, s.masker)
	if !ok {
		v.rawDesynced = true
		return
	}
	if len(v.rawWorking) == 0 || unmasked.old == "" {
		v.rawWorking = renderDocumentBytes(s.doc, unmasked.replacement)
		return
	}
	if updated, matched := spliceRawBytes(s.path, v.rawWorking, s.doc.dominantCRLF, unmasked); matched {
		v.rawWorking = updated
		return
	}
	v.rawDesynced = true
}

func spliceRawBytes(path string, raw []byte, dominantCRLF bool, step appliedReplace) ([]byte, bool) {
	curDoc, err := decodeDocument(path, raw)
	if err != nil {
		return nil, false
	}
	matches := exactMatches(string(curDoc.view), step.old)
	if len(matches) == 0 || (!step.all && len(matches) != 1) {
		return nil, false
	}
	body := []byte(step.replacement)
	if dominantCRLF {
		body = []byte(strings.ReplaceAll(step.replacement, "\n", "\r\n"))
	}
	var out []byte
	cursor := 0
	for _, m := range matches {
		start, end := curDoc.rawOffset(m.start), curDoc.rawOffset(m.end)
		out = append(out, raw[cursor:start]...)
		out = append(out, body...)
		cursor = end
	}
	out = append(out, raw[cursor:]...)
	return out, true
}

func (v *magicViewState) finishDraft(ctx context.Context) ([]byte, string, error) {
	candidate, err := v.unmaskedCandidate()
	if err != nil {
		return nil, "", err
	}
	if syntaxMsg, err := v.checkSyntaxRegression(ctx, candidate); err != nil || syntaxMsg != "" {
		return nil, syntaxMsg, err
	}
	after := v.stagedBytes(candidate)
	if len(after) > magicMaxDraftBytes {
		return nil, "", reasoned(tool.ReasonResourceLimit, fmt.Errorf("patch: %s exceeds 16 MiB after edit", v.session.path))
	}
	return after, "", nil
}

func (v *magicViewState) stagedBytes(candidate string) []byte {
	if !v.rawDesynced {
		if curDoc, err := decodeDocument(v.session.path, v.rawWorking); err == nil && string(curDoc.view) == candidate {
			return v.rawWorking
		}
	}
	return renderDocumentBytes(v.session.doc, candidate)
}

func (v *magicViewState) unmaskedCandidate() (string, error) {
	if v.session.masker == nil {
		return v.working, nil
	}
	candidate, err := v.session.masker.UnmaskStrict(v.working)
	if err != nil {
		return "", reasoned(tool.ReasonPermissionDenied, fmt.Errorf("patch: secret placeholder cannot be restored: %w", err))
	}
	return candidate, nil
}

func (v *magicViewState) checkSyntaxRegression(ctx context.Context, candidate string) (string, error) {
	if !v.session.beforeParses {
		return "", nil
	}
	report, clean, err := syntaxParses(ctx, v.session.path, candidate)
	if err != nil || clean {
		return "", err
	}
	return diagnoseBufferSyntax(ctx, syntaxDiagInput{
		path:      v.session.path,
		original:  v.session.rawContent,
		display:   v.working,
		applied:   v.applied,
		errorLine: report.ErrorLine,
		masker:    v.session.masker,
	})
}

func renderDocumentBytes(doc document, body string) []byte {
	rendered := doc.render(body)
	if doc.bom {
		return append([]byte{0xef, 0xbb, 0xbf}, rendered...)
	}
	return rendered
}

func magicToolResult(call model.ToolCall, text string, isError bool) model.ToolResult {
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		quoted = jsontext.Value(`""`)
	}
	return model.ToolResult{
		ID:      call.ID,
		Name:    call.Name,
		Output:  jsontext.Value(quoted),
		IsError: isError,
	}
}

func replaceAttemptKey(in replaceInput) string {
	key := struct {
		Old string `json:"old_string"`
		New string `json:"new_string"`
		All bool   `json:"replace_all"`
	}{Old: in.old, New: in.newText, All: in.replaceAll}
	data, _ := json.Marshal(key)
	return string(data)
}
