package orchestrate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	corescript "github.com/gosuda/dalgona/internal/dal/script"
	corescripthost "github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	externalPrompt             = "dalgona run "
	externalRecipePrompt       = "run "
	externalCommandPrompt      = "dalgona command "
	externalSessionStartPrompt = "dalgona session_start "
)

type Config struct {
	Core        corescripthost.Config
	Plugins     *Plugins
	HookTimeout time.Duration
}

func NewExtension(cfg Config) agent.ExtensionFactory {
	cfg = normalizeConfig(cfg)
	plugins := scopedPlugins(cfg)
	return func(t *agent.Thread) agent.Extension {
		return extension{
			thread:  t,
			mode:    cfg.Core.Mode,
			modeFn:  cfg.Core.ModeFn,
			eval:    cfg.Core.Eval,
			plugins: plugins,
			fx:      corescripthost.NewEffects(t, cfg.Core),
		}
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Core.Logger == nil {
		cfg.Core.Logger = slog.Default()
	}
	return cfg
}

func scopedPlugins(cfg Config) *Plugins {
	if cfg.Plugins != nil && cfg.HookTimeout > 0 {
		return cfg.Plugins.WithHookTimeout(cfg.HookTimeout)
	}
	return cfg.Plugins
}

func PluginCommands(cfg Config) []Command {
	if cfg.Plugins == nil {
		return nil
	}
	return cfg.Plugins.Commands()
}

func RunPluginCommand(ctx context.Context, t *agent.Thread, cfg Config, call CommandCall) (corescript.Outcome, error) {
	cfg = normalizeConfig(cfg)
	plugins := scopedPlugins(cfg)
	if plugins == nil {
		return corescript.Outcome{}, fmt.Errorf("unknown command %s", call.Name)
	}
	if call.RunID == "" {
		call.RunID = t.ID() + "/command/" + call.Name
	}
	fx := corescripthost.NewEffects(t, cfg.Core)
	var outcome corescript.Outcome
	err := t.RunExternalTurn(ctx, externalCommandPrompt+call.Name, func(ctx context.Context) error {
		var runErr error
		outcome, runErr = plugins.RunCommand(ctx, fx, call)
		return runErr
	})
	return outcome, err
}

func EmitSessionStart(ctx context.Context, t *agent.Thread, cfg Config) error {
	cfg = normalizeConfig(cfg)
	plugins := scopedPlugins(cfg)
	if plugins == nil || len(plugins.hooks(EventSessionStart)) == 0 {
		return nil
	}
	payload, err := encodeSessionStartPayload(t.ID())
	if err != nil {
		return err
	}
	fx := corescripthost.NewEffects(t, cfg.Core)
	return t.RunExternalTurn(ctx, externalSessionStartPrompt+t.ID(), func(ctx context.Context) error {
		return plugins.Emit(ctx, fx, t.ID()+"/"+EventSessionStart, EventSessionStart, payload)
	})
}

func RunThreadWorkflow(ctx context.Context, t *agent.Thread, cfg Config, w Workflow) (corescript.Outcome, error) {
	cfg = normalizeConfig(cfg)
	fx := corescripthost.NewEffects(t, cfg.Core)
	var outcome corescript.Outcome
	err := t.RunExternalTurn(ctx, externalPrompt+w.Entry, func(ctx context.Context) error {
		var runErr error
		outcome, runErr = RunWorkflow(ctx, fx, w)
		return runErr
	})
	return outcome, err
}

type extension struct {
	thread  *agent.Thread
	mode    config.ToolMode
	modeFn  func() config.ToolMode
	eval    config.EvalConfig
	plugins *Plugins
	fx      corescript.Effects
}

func (e extension) toolMode() config.ToolMode {
	if e.modeFn != nil {
		return e.modeFn()
	}
	return e.mode
}

func (e extension) Tools(builtin []tool.Tool) []tool.Tool {
	tools := builtin
	if e.plugins != nil {
		tools = append(tools, e.plugins.Tools(e.fx)...)
	}
	specs := make([]tool.Spec, len(tools))
	for i, item := range tools {
		specs[i] = item.Spec()
	}
	return append(tools, corescript.NewEval(e.fx, corescript.EvalOptions{Mode: e.toolMode(), Tools: specs, Config: e.eval}))
}

func (e extension) Visible(specs []tool.Spec) []tool.Spec {
	return corescript.ModelTools(e.toolMode(), specs)
}

func (e extension) Direct(name string) error { return corescript.CheckDirect(e.toolMode(), name) }

func (e extension) ToolCall(ctx context.Context, call tool.Call) (agent.HookVerdict, error) {
	if e.plugins == nil {
		return agent.HookVerdict{}, nil
	}
	decision, err := e.plugins.ToolCall(ctx, e.fx, call.ID, call)
	return agent.HookVerdict{Decision: decision.Decision, Reason: decision.Reason, By: decision.By}, err
}

func (e extension) ToolResult(ctx context.Context, call tool.Call, completed event.ToolCompleted) error {
	if e.plugins == nil {
		return nil
	}
	added, err := e.plugins.ToolResult(ctx, e.fx, CompletedCall{Call: call, Output: completed.Output, IsError: !completed.OK})
	if len(added) == 0 {
		return err
	}
	status, statusErr := e.thread.Status()
	if statusErr != nil {
		return errors.Join(err, statusErr)
	}
	for _, hook := range added {
		note := agent.Note{Advisor: hook.By, Severity: "concern", Text: hook.Text, ReviewSeq: status.Head, Delivery: agent.DeliverySteer}
		_, deliverErr := e.thread.Deliver(ctx, note)
		err = errors.Join(err, deliverErr)
	}
	return err
}

func (e extension) TurnEnd(ctx context.Context, turnID, status string) error {
	if e.plugins == nil {
		return nil
	}
	payload, err := encodeTurnEndPayload(e.thread.ID(), turnID, status)
	if err != nil {
		return err
	}
	return e.plugins.Emit(ctx, e.fx, turnID+"/turn_end", EventTurnEnd, payload)
}

func (e extension) MatchExternalTurn(_ context.Context, turnID string) (bool, error) {
	records, _, err := e.thread.Records()
	if err != nil {
		return false, err
	}
	matched := false
	for _, item := range records {
		if e.vetoed(item, turnID) {
			return false, nil
		}
		if hit, ok := e.prompted(item, turnID); ok {
			matched = hit
		}
	}
	return matched, nil
}

func (e extension) vetoed(item event.Seqd, turnID string) bool {
	value, ok := item.Event.(event.AssistantMessage)
	return ok && value.TurnID == turnID
}

func (e extension) prompted(item event.Seqd, turnID string) (bool, bool) {
	value, ok := item.Event.(event.UserMessage)
	if !ok || value.TurnID != turnID || value.Kind != string(agent.InputPrompt) || !value.Verbatim {
		return false, false
	}
	text, err := e.thread.LoadText(value.Text, value.TextBlob)
	return err == nil && (strings.HasPrefix(text, externalPrompt) || strings.HasPrefix(text, externalRecipePrompt)), true
}

func (e extension) ResumeExternalTurn(ctx context.Context) error {
	records, state, err := e.thread.Records()
	if err != nil {
		return err
	}
	if isRecipeExternalTurn(e.thread, records) {
		return e.resumeRecipeExternalTurn(ctx, records, state)
	}
	if _, ok := state.Scripts[e.thread.ID()]; !ok {
		for _, item := range slices.Backward(records) {
			if done, match := item.Event.(event.ScriptCompleted); match && done.RunID == e.thread.ID() {
				return scriptCompletedError(done)
			}
		}
		return agent.ErrExternalTurnInterrupted
	}
	if nestedErr := e.thread.RecoverNested(ctx, e.thread.ID()+"/"); nestedErr != nil {
		return nestedErr
	}
	_, err = RunWorkflow(ctx, e.fx, Workflow{ID: e.thread.ID()})
	return err
}

func isRecipeExternalTurn(thread *agent.Thread, records []event.Seqd) bool {
	for _, item := range slices.Backward(records) {
		if _, ok := item.Event.(event.TurnStarted); ok {
			return false
		}
		value, ok := item.Event.(event.UserMessage)
		if !ok || value.Kind != string(agent.InputPrompt) || !value.Verbatim {
			continue
		}
		text, err := thread.LoadText(value.Text, value.TextBlob)
		return err == nil && strings.HasPrefix(text, externalRecipePrompt)
	}
	return false
}

func (e extension) resumeRecipeExternalTurn(ctx context.Context, records []event.Seqd, state event.State) error {
	runID, done, hasDone := latestTurnRecipeScript(records, state)
	if hasDone {
		return scriptCompletedError(done)
	}
	if runID != "" {
		if nestedErr := e.thread.RecoverNested(ctx, runID+"/"); nestedErr != nil {
			return nestedErr
		}
	}
	return agent.ErrExternalTurnInterrupted
}

func scriptCompletedError(done event.ScriptCompleted) error {
	if done.OK {
		return nil
	}
	return errors.New(cmp.Or(done.Error, "orchestrate: recorded script failed"))
}

func latestTurnRecipeScript(records []event.Seqd, state event.State) (string, event.ScriptCompleted, bool) {
	for _, item := range slices.Backward(records) {
		switch value := item.Event.(type) {
		case event.TurnStarted:
			return "", event.ScriptCompleted{}, false
		case event.ScriptCompleted:
			if _, open := state.Scripts[value.RunID]; !open {
				return "", value, true
			}
		case event.ScriptStarted:
			if _, open := state.Scripts[value.RunID]; open {
				return value.RunID, event.ScriptCompleted{}, false
			}
			return "", event.ScriptCompleted{}, false
		}
	}
	return "", event.ScriptCompleted{}, false
}

func encodeSessionStartPayload(threadID string) (jsontext.Value, error) {
	var payload bytes.Buffer
	encoder := model.NewJSONEncoder(&payload)
	encoder.BeginObject()
	encoder.StringKey("thread", threadID)
	encoder.EndObject()
	if err := encoder.Err(); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(payload.Bytes()), nil
}

func encodeTurnEndPayload(threadID, turnID, status string) (jsontext.Value, error) {
	var payload bytes.Buffer
	encoder := model.NewJSONEncoder(&payload)
	encoder.BeginObject()
	encoder.StringKey("thread", threadID)
	encoder.StringKey("turn", turnID)
	encoder.StringKey("status", status)
	encoder.EndObject()
	if err := encoder.Err(); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(payload.Bytes()), nil
}
