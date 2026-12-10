package scripthost

import (
	"context"
	"embed"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/script"
)

//go:embed recipes/*.star
var embeddedRecipes embed.FS

type RecipeInfo struct {
	Name    string
	Summary string
}

var builtinRecipeCatalog = []RecipeInfo{
	{Name: "boost", Summary: "Plan, cross-lens critique, parallel slice build, and independent verification."},
	{Name: "teamwork", Summary: "Lead breakdown with typed specialist workers."},
	{Name: "swarm", Summary: "Parallel worker pool executing claimed tasks."},
}

func BuiltinRecipes() []RecipeInfo {
	return slices.Clone(builtinRecipeCatalog)
}

func RecipeSource(name string) ([]byte, error) {
	if !slices.ContainsFunc(builtinRecipeCatalog, func(info RecipeInfo) bool { return info.Name == name }) {
		return nil, fmt.Errorf("scripthost: unknown builtin recipe %q", name)
	}
	src, err := embeddedRecipes.ReadFile("recipes/" + name + ".star")
	if err != nil {
		return nil, fmt.Errorf("scripthost: load recipe %q: %w", name, err)
	}
	return src, nil
}

func RunRecipe(ctx context.Context, t *agent.Thread, cfg Config, name string, data map[string]any) (jsontext.Value, error) {
	src, err := RecipeSource(name)
	if err != nil {
		return nil, err
	}
	argsRaw, err := encodeRecipeData(data)
	if err != nil {
		return nil, err
	}
	var result jsontext.Value
	run := recipeRun{name: name, src: src, args: argsRaw}
	runErr := t.RunExternalTurn(ctx, "recipe "+name, func(turnCtx context.Context) error {
		out, execErr := executeRecipeCell(turnCtx, t, cfg, run)
		result = out
		return execErr
	})
	if runErr != nil {
		return nil, runErr
	}
	return result, nil
}

type recipeRun struct {
	name string
	src  []byte
	args jsontext.Value
}

func encodeRecipeData(data map[string]any) (jsontext.Value, error) {
	if data == nil {
		return jsontext.Value("{}"), nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("scripthost: encode recipe data: %w", err)
	}
	return jsontext.Value(raw), nil
}

func executeRecipeCell(ctx context.Context, t *agent.Thread, cfg Config, run recipeRun) (jsontext.Value, error) {
	fx := NewEffects(t, cfg)
	runID := fmt.Sprintf("recipe-%s-%d", run.name, script.NewSeed())
	seed := script.NewSeed()
	start, cached, err := fx.Started(script.RunStart{ID: runID, Source: run.src, Entry: run.name + ".star", Args: run.args, Seed: seed})
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return outcomeValue(*cached)
	}
	dataVal, err := script.FromJSON(start.Args)
	if err != nil {
		return nil, fmt.Errorf("scripthost: decode recipe data: %w", err)
	}
	rt, env, end := script.NewRuntime(ctx, fx, start.ID, start.Seed)
	defer end()
	rt.WithContext(env)
	env["data"] = dataVal
	val, execErr := rt.ExecCell(ctx, start.Entry, start.Source, env)
	outcome := rt.Finish(ctx, val, execErr)
	if compErr := fx.Completed(start.ID, outcome); compErr != nil {
		return nil, compErr
	}
	return outcomeValue(outcome)
}

func outcomeValue(outcome script.Outcome) (jsontext.Value, error) {
	if outcome.Status != script.StatusCompleted {
		return nil, errors.New("scripthost: recipe failed: " + outcome.Error.Message)
	}
	return outcome.Value, nil
}
