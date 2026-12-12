package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/daemon"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

const runUsage = "run <boost|teamwork|swarm|path.star> [prompt] [--arg k=v ...]"

type scriptRun struct {
	Entry  string         `json:"entry"`
	Prompt string         `json:"prompt,omitzero"`
	Source string         `json:"source,omitzero"`
	Args   jsontext.Value `json:"args,omitzero"`
	Cwd    string         `json:"cwd"`
}

type workflowInvocation struct {
	entry  string
	prompt string
	args   jsontext.Value
}

var recipeNodeWorker = defaultRecipeNodeWorker

func runWorkflow(ctx context.Context, args []string, std stdio) int {
	inv, err := parseWorkflowInvocation(args)
	if err != nil {
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(std.errOut, "%s: %v\n", binary, err)
		}
		return usage(std, runUsage)
	}
	source, err := loadWorkflowSource(inv.entry)
	if err != nil {
		return fail(std, 1, err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(std, 1, fmt.Errorf("working directory: %w", err))
	}
	req := scriptRun{
		Entry:  inv.entry,
		Prompt: inv.prompt,
		Source: source,
		Args:   inv.args,
		Cwd:    cwd,
	}
	return callRemote(ctx, std, rpc.MethodScriptRun, req)
}

func parseWorkflowInvocation(args []string) (workflowInvocation, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return workflowInvocation{}, errors.New("recipe or .star file is required")
	}
	var pairs []string
	var promptParts []string
	for i := 1; i < len(args); i++ {
		if args[i] == "--arg" {
			if i+1 == len(args) {
				return workflowInvocation{}, errors.New("--arg requires k=v")
			}
			pairs = append(pairs, args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			return workflowInvocation{}, fmt.Errorf("unexpected argument %q", args[i])
		}
		promptParts = append(promptParts, args[i])
	}
	encoded, err := encodeWorkflowArgs(pairs)
	if err != nil {
		return workflowInvocation{}, err
	}
	return workflowInvocation{
		entry:  args[0],
		prompt: strings.Join(promptParts, " "),
		args:   encoded,
	}, nil
}

func loadWorkflowSource(entry string) (string, error) {
	if slices.Contains(scripthost.BuiltinRecipes(), entry) {
		return "", nil
	}
	if !strings.HasSuffix(entry, ".star") {
		return "", fmt.Errorf("unknown recipe %q: expected boost, teamwork, swarm, or a .star file", entry)
	}
	raw, err := os.ReadFile(entry)
	if err != nil {
		return "", fmt.Errorf("read workflow: %w", err)
	}
	return string(raw), nil
}

func encodeWorkflowArgs(pairs []string) (jsontext.Value, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return nil, fmt.Errorf("encode workflow args: %w", err)
	}
	for _, pair := range pairs {
		if err := writeArg(encoder, pair); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return nil, fmt.Errorf("encode workflow args: %w", err)
	}
	return jsontext.Value(bytes.TrimSpace(out.Bytes())), nil
}

func writeArg(encoder *jsontext.Encoder, pair string) error {
	key, value, ok := strings.Cut(pair, "=")
	if !ok || key == "" {
		return fmt.Errorf("--arg %q is not k=v", pair)
	}
	if err := encoder.WriteToken(jsontext.String(key)); err != nil {
		return fmt.Errorf("encode workflow arg %s: %w", key, err)
	}
	raw := jsontext.Value(value)
	if raw.IsValid() {
		return encoder.WriteValue(raw)
	}
	return encoder.WriteToken(jsontext.String(value))
}

func scriptExtension(host *agent.Host, d *battery.Daemon, native *daemon.Native) rpcserver.Extension {
	return func(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
		var run scriptRun
		if err := json.Unmarshal(params, &run); err != nil || run.Entry == "" {
			return nil, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "invalid params: " + rpc.MethodScriptRun + " needs entry"}
		}
		return runOnThread(ctx, host, d, native, run)
	}
}

func runOnThread(ctx context.Context, host *agent.Host, d *battery.Daemon, native *daemon.Native, run scriptRun) (_ jsontext.Value, err error) {
	plan, err := compileScriptRun(run)
	if err != nil {
		return rpc.Marshal(rpc.CommandResult{ExitCode: 1, Output: err.Error() + "\n"})
	}
	thread, err := host.Start(ctx, agent.ThreadSpec{Cwd: run.Cwd})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, thread.Close()) }()
	var onSnapshot func(agent.TopologySnapshot)
	if native != nil {
		native.RecordTopology(thread.ID(), plan.TopologySnapshot())
		defer native.ClearTopology(thread.ID())
		onSnapshot = func(snap agent.TopologySnapshot) {
			native.RecordTopology(thread.ID(), snap)
		}
	}
	var postbox *orchestrate.Postbox
	if d != nil {
		postbox = d.Postbox()
	}
	spec := orchestrate.RunSpec{
		RunID:           thread.ID(),
		RepoDir:         run.Cwd,
		SharedWorkspace: !isGitDir(run.Cwd),
		Worker:          recipeNodeWorker(thread),
		Postbox:         postbox,
		OnSnapshot:      onSnapshot,
	}
	res, runErr := runOrchestrateInScriptTurn(ctx, thread, plan, run.Args, spec)
	if runErr != nil {
		return rpc.Marshal(rpc.CommandResult{ExitCode: 1, Output: runErr.Error() + "\n"})
	}
	return rpc.Marshal(rpc.CommandResult{ExitCode: 0, Output: formatRunOutput(res.Final)})
}

func runOrchestrateInScriptTurn(ctx context.Context, thread *agent.Thread, plan scripthost.CompiledPlan, args jsontext.Value, spec orchestrate.RunSpec) (orchestrate.RunResult, error) {
	entry := cmp.Or(plan.Recipe, "graph")
	source, err := json.Marshal(plan)
	if err != nil {
		return orchestrate.RunResult{}, fmt.Errorf("encode workflow plan: %w", err)
	}
	var res orchestrate.RunResult
	err = thread.RunExternalTurn(ctx, "run "+entry, func(turnCtx context.Context) error {
		fx := scripthost.NewEffects(thread, scripthost.Config{})
		startArgs := args
		if len(startArgs) == 0 {
			startArgs = jsontext.Value("null")
		}
		start, cached, startErr := fx.Started(script.RunStart{
			ID:     thread.ID(),
			Source: source,
			Entry:  entry,
			Args:   startArgs,
			Seed:   script.NewSeed(),
		})
		if startErr != nil {
			return startErr
		}
		if cached != nil {
			return nil
		}
		var runErr error
		res, runErr = orchestrate.Run(turnCtx, plan, spec)
		outcome := script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value("null")}
		if runErr != nil {
			outcome = script.Outcome{Status: script.StatusFailed, Error: script.Failure{Message: runErr.Error()}}
		}
		return errors.Join(runErr, fx.Completed(start.ID, outcome))
	})
	return res, err
}

func compileScriptRun(run scriptRun) (scripthost.CompiledPlan, error) {
	var extra map[string]any
	if len(run.Args) > 0 {
		if err := json.Unmarshal(run.Args, &extra); err != nil {
			return scripthost.CompiledPlan{}, fmt.Errorf("invalid workflow args: %w", err)
		}
	}
	input := scripthost.CompileInput{
		Goal:      strings.TrimSpace(run.Prompt),
		ExtraArgs: extra,
	}
	if slices.Contains(scripthost.BuiltinRecipes(), run.Entry) && run.Source == "" {
		input.Recipe = run.Entry
		return scripthost.Compile(input)
	}
	if run.Source == "" {
		return scripthost.CompiledPlan{}, fmt.Errorf("recipe %q requires source", run.Entry)
	}
	input.Recipe = strings.TrimSuffix(filepath.Base(run.Entry), ".star")
	input.Source = []byte(run.Source)
	return scripthost.Compile(input)
}

func defaultRecipeNodeWorker(thread *agent.Thread) orchestrate.WorkerFunc {
	return func(ctx context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
		callID := thread.ID() + "/" + in.Node.ID
		var registeredChildID string
		defer func() {
			if in.Postbox != nil && registeredChildID != "" {
				in.Postbox.Unregister(registeredChildID)
			}
		}()
		req := agent.TaskRequest{
			Prompt:    in.Prompt,
			Cwd:       in.Workspace,
			Model:     in.Node.Role,
			EditStyle: in.Node.EditStyle,
			ReadOnly:  len(in.Node.Writes) == 0,
			OnChildCreated: func(childID string) {
				if in.Postbox == nil {
					return
				}
				registeredChildID = childID
				_ = in.Postbox.Register(ctx, orchestrate.PostboxEndpoint{
					ThreadID:  childID,
					SessionID: thread.ID(),
					RunID:     cmp.Or(in.RunID, thread.ID()),
					AgentID:   in.Node.ID,
					State:     orchestrate.StateRunning,
				})
			},
		}
		text, err := scripthost.SuperviseYield(ctx, thread, callID, req)
		if err != nil {
			return orchestrate.WorkerOutput{}, err
		}
		return orchestrate.WorkerOutput{Text: text}, nil
	}
}

func isGitDir(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func formatRunOutput(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}
