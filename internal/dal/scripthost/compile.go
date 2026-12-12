package scripthost

import (
	"cmp"
	"embed"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/script"
)

const (
	recipeStepLimit   = 1_000_000
	recipeEntryPrefix = "recipe:"
	nodeStatePending  = "pending"
	boostScratchNode  = "verify"
)

//go:embed boost.star teamwork.star swarm.star
var embeddedRecipes embed.FS

var builtinRecipeNames = []string{"boost", "teamwork", "swarm"}

func BuiltinRecipes() []string {
	return slices.Clone(builtinRecipeNames)
}

func RecipeSource(name string) ([]byte, error) {
	if !slices.Contains(builtinRecipeNames, name) {
		return nil, fmt.Errorf("scripthost: unknown builtin recipe %q", name)
	}
	return embeddedRecipes.ReadFile(name + ".star")
}

type SliceSpec struct {
	ID        string   `json:"id"`
	Role      string   `json:"role,omitempty"`
	EditStyle string   `json:"editStyle,omitempty"`
	Prompt    string   `json:"prompt,omitempty"`
	Writes    []string `json:"writes,omitempty"`
}

type CompileInput struct {
	Recipe    string
	Source    []byte
	Graph     *Graph
	Goal      string
	Slices    []SliceSpec
	ExtraArgs map[string]any
}

type CompiledPlan struct {
	Recipe string      `json:"recipe"`
	Graph  Graph       `json:"graph"`
	Lease  LeasePolicy `json:"lease,omitzero"`
}

type recipeLeaseDoc struct {
	MaxLeaseIdleSeconds   int `json:"max_lease_idle_seconds"`
	HeartbeatSeconds      int `json:"heartbeat_seconds"`
	MaxStagnationFailures int `json:"max_stagnation_failures"`
}

type recipeOutputDoc struct {
	Recipe string          `json:"recipe"`
	Nodes  jsontext.Value  `json:"nodes"`
	Lease  *recipeLeaseDoc `json:"lease,omitzero"`
}

func Compile(input CompileInput) (CompiledPlan, error) {
	if input.Graph != nil {
		return compileGraph(cmp.Or(input.Recipe, "custom"), *input.Graph)
	}
	src, name, err := resolveRecipeSource(input)
	if err != nil {
		return CompiledPlan{}, err
	}
	raw, err := evalRecipeStarlark(name, src, input)
	if err != nil {
		return CompiledPlan{}, err
	}
	plan, err := decodeCompiledRecipe(name, raw)
	if err != nil {
		return CompiledPlan{}, err
	}
	if len(input.Source) == 0 && name == "boost" {
		markScratchNode(plan.Graph.Nodes, boostScratchNode)
	}
	return plan, nil
}

func markScratchNode(nodes []Node, id string) {
	for i := range nodes {
		nodes[i].Scratch = nodes[i].ID == id
	}
}

func compileGraph(recipe string, g Graph) (CompiledPlan, error) {
	cloned := cloneGraph(g)
	if err := Validate(cloned); err != nil {
		return CompiledPlan{}, err
	}
	return CompiledPlan{Recipe: recipe, Graph: cloned}, nil
}

func cloneGraph(g Graph) Graph {
	nodes := make([]Node, len(g.Nodes))
	for i, n := range g.Nodes {
		n.Needs = slices.Clone(n.Needs)
		n.Writes = slices.Clone(n.Writes)
		n.Scratch = false
		slices.Sort(n.Needs)
		slices.Sort(n.Writes)
		nodes[i] = n
	}
	return Graph{Nodes: nodes}
}

func resolveRecipeSource(input CompileInput) ([]byte, string, error) {
	if len(input.Source) > 0 {
		return input.Source, cmp.Or(input.Recipe, "custom"), nil
	}
	if input.Recipe == "" {
		return nil, "", errors.New("scripthost: recipe, source, or graph is required")
	}
	src, err := RecipeSource(input.Recipe)
	if err != nil {
		return nil, "", err
	}
	return src, input.Recipe, nil
}

func evalRecipeStarlark(name string, src []byte, input CompileInput) (jsontext.Value, error) {
	opts := &syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true, Recursion: true}
	thread := &starlark.Thread{Name: recipeEntryPrefix + name}
	thread.SetMaxExecutionSteps(recipeStepLimit)
	specVal, err := buildRecipeSpecValue(input)
	if err != nil {
		return nil, err
	}
	globals, err := starlark.ExecFileOptions(opts, thread, name+".star", src, starlark.StringDict{"spec": specVal})
	if err != nil {
		return nil, fmt.Errorf("scripthost: compile recipe %s: %w", name, err)
	}
	resultVal, err := extractRecipeValue(thread, globals, specVal)
	if err != nil {
		return nil, fmt.Errorf("scripthost: compile recipe %s: %w", name, err)
	}
	return script.ToJSON(resultVal)
}

func buildRecipeSpecValue(input CompileInput) (starlark.Value, error) {
	payload := map[string]any{}
	maps.Copy(payload, input.ExtraArgs)
	if input.Goal != "" {
		payload["goal"] = input.Goal
	}
	if len(input.Slices) > 0 {
		payload["slices"] = input.Slices
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return script.FromJSON(encoded)
}

func extractRecipeValue(thread *starlark.Thread, globals starlark.StringDict, specVal starlark.Value) (starlark.Value, error) {
	if fn, ok := globals["build"]; ok {
		callable, isCallable := fn.(starlark.Callable)
		if !isCallable {
			return nil, errors.New("build must be callable")
		}
		return starlark.Call(thread, callable, starlark.Tuple{specVal}, nil)
	}
	if planVal, ok := globals["plan"]; ok {
		return planVal, nil
	}
	if graphVal, ok := globals["graph"]; ok {
		return graphVal, nil
	}
	return nil, errors.New("recipe must define build(spec), plan, or graph")
}

func decodeCompiledRecipe(fallbackName string, raw jsontext.Value) (CompiledPlan, error) {
	var doc recipeOutputDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return CompiledPlan{}, fmt.Errorf("scripthost: invalid recipe output: %w", err)
	}
	if len(doc.Nodes) == 0 {
		return CompiledPlan{}, errors.New("scripthost: recipe output missing nodes")
	}
	wrapped := append(append([]byte(`{"nodes":`), doc.Nodes...), '}')
	graph, err := Parse(wrapped)
	if err != nil {
		return CompiledPlan{}, err
	}
	plan := CompiledPlan{Recipe: cmp.Or(doc.Recipe, fallbackName), Graph: graph}
	if doc.Lease != nil {
		plan.Lease = LeasePolicy{
			MaxLeaseIdle:          time.Duration(doc.Lease.MaxLeaseIdleSeconds) * time.Second,
			HeartbeatInterval:     time.Duration(doc.Lease.HeartbeatSeconds) * time.Second,
			MaxStagnationFailures: doc.Lease.MaxStagnationFailures,
		}
	}
	return plan, nil
}

func (p CompiledPlan) TopologySnapshot() agent.TopologySnapshot {
	snap := agent.TopologySnapshot{
		Recipe: p.Recipe,
		Nodes:  make([]agent.TopologyNode, 0, len(p.Graph.Nodes)),
	}
	for _, n := range p.Graph.Nodes {
		snap.Nodes = append(snap.Nodes, agent.TopologyNode{
			ID:     n.ID,
			Label:  n.ID,
			Role:   cmp.Or(n.Role, "explorer"),
			State:  nodeStatePending,
			Needs:  slices.Clone(n.Needs),
			Writes: slices.Clone(n.Writes),
		})
		for _, need := range n.Needs {
			snap.Edges = append(snap.Edges, agent.TopologyEdge{From: need, To: n.ID, Kind: "needs"})
		}
	}
	snap.ActiveCount, snap.DoneCount, snap.FailedCount = agent.CountTopologyNodes(snap.Nodes)
	snap.D2Source = agent.RenderTopologyD2(snap)
	return snap
}
