package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

const (
	rootGrantOnceLabel       = "Allow once"
	rootGrantThreadLabel     = "Allow for this thread"
	rootGrantDenyLabel       = "Deny"
	sandboxRetryAbortMessage = "sandbox denial retry aborted: this command was already blocked by the sandbox; change approach, escalate, or switch sandbox mode"
)

type execDenialMeta struct {
	Denial *runner.DenialDiagnosis `json:"sandbox_denial"`
}

func sandboxDenialFromMeta(meta jsontext.Value) *runner.DenialDiagnosis {
	if !bytes.Contains(meta, []byte(`"sandbox_denial"`)) {
		return nil
	}
	var decoded execDenialMeta
	if err := json.Unmarshal(meta, &decoded); err != nil {
		return nil
	}
	return decoded.Denial
}

func sandboxDenialFromResult(result tool.Result, sandbox runner.Sandbox) *runner.DenialDiagnosis {
	if result.OK {
		return nil
	}
	if diag := sandboxDenialFromMeta(result.Meta); diag != nil {
		return diag
	}
	if result.ExitCode == nil || *result.ExitCode == 0 {
		return nil
	}
	return runner.ClassifyDenial(*result.ExitCode, result.Output, sandbox)
}

func hasSandboxDenialEvent(done event.ToolCompleted) bool {
	if done.OK {
		return false
	}
	if sandboxDenialFromMeta(done.Meta) != nil {
		return true
	}
	return strings.HasPrefix(done.Output, "[sandbox] ") || strings.Contains(done.Output, "\n[sandbox] ")
}

func grantableBlockedDir(dir string) (string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(dir))
	if cleaned == "" || !filepath.IsAbs(cleaned) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", false
	}
	resolved = filepath.Clean(resolved)
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", false
	}
	if filepath.Dir(resolved) == resolved {
		return "", false
	}
	return resolved, true
}

func rootGrantQuestions(blockedDir, hint string) []Question {
	text := "Sandbox blocked write access to " + blockedDir + ". Allow write access?"
	if hint != "" {
		text = hint + " Allow write access to " + blockedDir + "?"
	}
	return []Question{{
		Kind:   QuestionKindSandboxRootGrant,
		Header: "Sandbox Root",
		Text:   text,
		Options: []QuestionOption{
			{
				ID:          OptionIDSandboxGrantOnce,
				Label:       rootGrantOnceLabel,
				Description: "Retry this command once with temporary write access to " + blockedDir + ".",
			},
			{
				ID:          OptionIDSandboxGrantThread,
				Label:       rootGrantThreadLabel,
				Description: "Grant write access to " + blockedDir + " for this thread and retry.",
			},
			{
				ID:          OptionIDSandboxDeny,
				Label:       rootGrantDenyLabel,
				Description: "Keep current sandbox roots and return the error.",
			},
		},
		NoOther: true,
	}}
}

func rootGrantChoiceFrom(reply asktool.Reply) string {
	if reply.Outcome != asktool.OutcomeAnswered || len(reply.Answers) != 1 || len(reply.Answers[0]) != 1 {
		return OptionIDSandboxDeny
	}
	switch reply.Answers[0][0] {
	case OptionIDSandboxGrantOnce, rootGrantOnceLabel:
		return OptionIDSandboxGrantOnce
	case OptionIDSandboxGrantThread, rootGrantThreadLabel:
		return OptionIDSandboxGrantThread
	case OptionIDSandboxDeny, rootGrantDenyLabel:
		return OptionIDSandboxDeny
	}
	return OptionIDSandboxDeny
}

func (w *worker) canOfferRootGrant(diag *runner.DenialDiagnosis, sandbox runner.Sandbox) (string, bool) {
	if diag == nil || sandbox.Mode != runner.SandboxWorkspaceWrite {
		return "", false
	}
	if w.t.created.Runner != "local" || w.t.created.Advisor != "" {
		return "", false
	}
	return grantableBlockedDir(diag.BlockedDir)
}

func (w *worker) offerSandboxRootGrant(ctx context.Context, callID string, diag *runner.DenialDiagnosis, sandbox runner.Sandbox) (string, bool) {
	dir, ok := w.canOfferRootGrant(diag, sandbox)
	if !ok {
		return "", false
	}
	requestID, reply, err := w.sandboxAsker().askTypedWithID(ctx, callID, rootGrantQuestions(dir, diag.Hint))
	if err != nil {
		return "", false
	}
	switch rootGrantChoiceFrom(reply) {
	case OptionIDSandboxGrantOnce:
		return dir, true
	case OptionIDSandboxGrantThread:
		grant := event.SandboxRootGranted{RequestID: requestID, Root: dir, Reason: diag.Hint}
		if _, err := w.t.appendEvents(context.WithoutCancel(ctx), grant); err != nil {
			return "", false
		}
		return dir, true
	}
	return "", false
}

func (w *worker) recoverExecDenial(ctx context.Context, p *prepared, env tool.Env, result tool.Result) (tool.Result, *outputTee, error) {
	diag := sandboxDenialFromResult(result, env.Sandbox)
	dir, granted := w.offerSandboxRootGrant(ctx, url.PathEscape(p.call.ID), diag, env.Sandbox)
	if !granted {
		return result, nil, nil
	}
	compiled, err := w.compileWorkerSandbox(p.verdict, []string{dir})
	if err != nil {
		return result, nil, nil
	}
	retryEnv := env
	retryEnv.Sandbox = compiled.Sandbox()
	retryID := p.processID() + "-grant"
	p.execID = retryID
	tee := w.t.teeOutput(w.t.runner, retryID, p.call.ID)
	retryEnv.Runner = tee
	call := p.toolCall()
	retryRes, retryErr := p.tool.Run(withWorker(ctx, w), call, retryEnv)
	return retryRes, tee, retryErr
}

func (w *worker) sandboxDenialRetryAborted(ctx context.Context, name string, args jsontext.Value) (bool, error) {
	if name != "exec" {
		return false, nil
	}
	fields, err := readArgFields(args)
	if err != nil || fields.escalate || isBackgroundControlAction(fields.action) {
		return false, nil
	}
	v, err := w.t.view(ctx)
	if err != nil {
		return false, err
	}
	return w.denialRepeatedInPath(event.ActivePath(v.records), callKey(name, args))
}

func isBackgroundControlAction(action string) bool {
	return action == "poll" || action == "stop" || action == "list"
}

func (w *worker) denialRepeatedInPath(path []event.Seqd, targetKey string) (bool, error) {
	completed := make(map[string]event.ToolCompleted)
	for i := len(path) - 1; i >= 0; i-- {
		switch value := path[i].Event.(type) {
		case event.UserMessage, event.SandboxRootGranted, event.SandboxChosen:
			return false, nil
		case event.ToolCompleted:
			completed[value.CallID] = value
		case event.ToolStarted:
			match, err := w.matchesDeniedExec(value, completed, targetKey)
			if err != nil || match {
				return match, err
			}
		}
	}
	return false, nil
}

func (w *worker) matchesDeniedExec(started event.ToolStarted, completed map[string]event.ToolCompleted, targetKey string) (bool, error) {
	if started.Tool != "exec" {
		return false, nil
	}
	done, ok := completed[started.CallID]
	if !ok || !hasSandboxDenialEvent(done) {
		return false, nil
	}
	rawArgs, err := w.t.host.loadRaw(started.Args, started.ArgsBlob)
	if err != nil {
		return false, err
	}
	return callKey(started.Tool, rawArgs) == targetKey, nil
}
