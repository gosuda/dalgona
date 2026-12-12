package scripthost

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const dagExternalPrompt = "run "

type JudgeFactory func(ctx context.Context, model, threadModel string) (decide.Client, error)

type Config struct {
	Judge  JudgeFactory
	Mode   config.ToolMode
	ModeFn func() config.ToolMode
	Eval   config.EvalConfig
	Logger *slog.Logger
}

func NewEffects(t *agent.Thread, cfg Config) *effects {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &effects{t: t, judge: cfg.Judge, log: cfg.Logger, idx: newEffectCache()}
}

func New(cfg Config) agent.ExtensionFactory {
	return func(t *agent.Thread) agent.Extension {
		return extension{thread: t, mode: cfg.Mode, modeFn: cfg.ModeFn, eval: cfg.Eval, fx: *NewEffects(t, cfg)}
	}
}

type extension struct {
	thread *agent.Thread
	mode   config.ToolMode
	modeFn func() config.ToolMode
	eval   config.EvalConfig
	fx     effects
}

func (e extension) toolMode() config.ToolMode {
	if e.modeFn != nil {
		return e.modeFn()
	}
	return e.mode
}

func (e extension) Tools(builtin []tool.Tool) []tool.Tool {
	specs := make([]tool.Spec, len(builtin))
	for i, item := range builtin {
		specs[i] = item.Spec()
	}
	return append(builtin, script.NewEval(e.fx, script.EvalOptions{Mode: e.toolMode(), Tools: specs, Config: e.eval}))
}

func (e extension) Visible(specs []tool.Spec) []tool.Spec {
	return script.ModelTools(e.toolMode(), specs)
}

func (e extension) Direct(name string) error { return script.CheckDirect(e.toolMode(), name) }

func (e extension) ToolCall(context.Context, tool.Call) (agent.HookVerdict, error) {
	return agent.HookVerdict{}, nil
}

func (e extension) TurnEnd(context.Context, string, string) error { return nil }

func (e extension) MatchExternalTurn(_ context.Context, turnID string) (bool, error) {
	records, _, err := e.thread.Records()
	if err != nil {
		return false, err
	}
	matched := false
	for _, item := range records {
		if assistant, ok := item.Event.(event.AssistantMessage); ok && assistant.TurnID == turnID {
			return false, nil
		}
		if hit, ok := e.dagPrompted(item, turnID); ok {
			matched = hit
		}
	}
	return matched, nil
}

func (e extension) dagPrompted(item event.Seqd, turnID string) (bool, bool) {
	value, ok := item.Event.(event.UserMessage)
	if !ok || value.TurnID != turnID || value.Kind != string(agent.InputPrompt) || !value.Verbatim {
		return false, false
	}
	text, err := e.thread.LoadText(value.Text, value.TextBlob)
	return err == nil && strings.HasPrefix(text, dagExternalPrompt), true
}

func (e extension) ResumeExternalTurn(ctx context.Context) error {
	records, state, err := e.thread.Records()
	if err != nil {
		return err
	}
	turnRecords := scopedRecords(records)
	started, ok := latestScriptStarted(turnRecords)
	if !ok {
		return agent.ErrExternalTurnInterrupted
	}
	if _, open := state.Scripts[started.RunID]; !open {
		if done, doneErr := completedScriptResult(turnRecords, started.RunID); done {
			return doneErr
		}
		return agent.ErrExternalTurnInterrupted
	}
	plan, err := e.loadPinnedPlan(started)
	if err != nil {
		return agent.ErrExternalTurnInterrupted
	}
	if nestedErr := e.thread.RecoverNested(ctx, started.RunID+"/"); nestedErr != nil {
		return nestedErr
	}
	spec := RunSpec{RunID: started.RunID}
	if graphHasWrites(plan.Graph) {
		spec.RepoDir = e.thread.Cwd()
	}
	res, execErr := runPlanWaves(ctx, &e.fx, started.RunID, plan, spec)
	return errors.Join(execErr, completePlanScript(&e.fx, started.RunID, res, execErr))
}

func (e extension) loadPinnedPlan(started event.ScriptStarted) (CompiledPlan, error) {
	pinned, err := e.fx.pinned(started)
	if err != nil {
		return CompiledPlan{}, err
	}
	var plan CompiledPlan
	if err := json.Unmarshal(pinned.Source, &plan); err != nil {
		return CompiledPlan{}, err
	}
	if err := Validate(plan.Graph); err != nil {
		return CompiledPlan{}, err
	}
	return plan, nil
}

func latestScriptStarted(records []event.Seqd) (event.ScriptStarted, bool) {
	for _, item := range slices.Backward(records) {
		if started, ok := item.Event.(event.ScriptStarted); ok {
			return started, true
		}
	}
	return event.ScriptStarted{}, false
}

func completedScriptResult(records []event.Seqd, runID string) (bool, error) {
	for _, item := range slices.Backward(records) {
		if done, ok := item.Event.(event.ScriptCompleted); ok && done.RunID == runID {
			if done.OK {
				return true, nil
			}
			return true, errors.New(cmp.Or(done.Error, "scripthost: recorded script failed"))
		}
	}
	return false, nil
}
