package orchestrate

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	corescript "github.com/gosuda/dalgona/internal/dal/script"
)

const (
	recipeStepLimit   = 1_000_000
	defaultParallel   = 8
	nodeStatePending  = "pending"
	nodeStateRunning  = "running"
	nodeStateDone     = "done"
	nodeStateFailed   = "failed"
	depOutputLimit    = 16384
	recipeEntryPrefix = "recipe:"
)

type SliceSpec struct {
	ID      string   `json:"id"`
	Profile string   `json:"profile,omitempty"`
	Prompt  string   `json:"prompt,omitempty"`
	Writes  []string `json:"writes,omitempty"`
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

type TopologyNode struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Role       string   `json:"role"`
	Model      string   `json:"model"`
	State      string   `json:"state"`
	Needs      []string `json:"needs"`
	Writes     []string `json:"writes"`
	Summary    string   `json:"summary"`
	DurationMs int64    `json:"durationMs"`
}

type TopologyEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type TopologySnapshot struct {
	Recipe      string         `json:"recipe"`
	ActiveCount int            `json:"activeCount"`
	DoneCount   int            `json:"doneCount"`
	FailedCount int            `json:"failedCount"`
	D2Source    string         `json:"d2Source"`
	Nodes       []TopologyNode `json:"nodes"`
	Edges       []TopologyEdge `json:"edges"`
}

type WorkerInput struct {
	Node      Node
	Prompt    string
	Workspace string
	DependsOn map[string]string
	Postbox   *Postbox
}

type WorkerOutput struct {
	Text    string
	Summary string
	Model   string
}

type WorkerFunc func(ctx context.Context, in WorkerInput) (WorkerOutput, error)

type RunSpec struct {
	RepoDir      string
	WorktreeRoot string
	Worker       WorkerFunc
	Postbox      *Postbox
	Leases       *LeaseTable
	MaxParallel  int
	OnSnapshot   func(TopologySnapshot)
}

type RunResult struct {
	Recipe   string
	Outputs  map[string]string
	Final    string
	Snapshot TopologySnapshot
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
	return decodeCompiledRecipe(name, raw)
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
		return nil, "", errors.New("orchestrate: recipe, source, or graph is required")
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
		return nil, fmt.Errorf("orchestrate: compile recipe %s: %w", name, err)
	}
	resultVal, err := extractRecipeValue(thread, globals, specVal)
	if err != nil {
		return nil, fmt.Errorf("orchestrate: compile recipe %s: %w", name, err)
	}
	return corescript.ToJSON(resultVal)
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
	return corescript.FromJSON(encoded)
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
		return CompiledPlan{}, fmt.Errorf("orchestrate: invalid recipe output: %w", err)
	}
	if len(doc.Nodes) == 0 {
		return CompiledPlan{}, errors.New("orchestrate: recipe output missing nodes")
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

func (p CompiledPlan) TopologySnapshot() TopologySnapshot {
	snap := TopologySnapshot{
		Recipe: p.Recipe,
		Nodes:  make([]TopologyNode, 0, len(p.Graph.Nodes)),
	}
	for _, n := range p.Graph.Nodes {
		snap.Nodes = append(snap.Nodes, TopologyNode{
			ID:     n.ID,
			Label:  n.ID,
			Role:   cmp.Or(n.Profile, "explorer"),
			State:  nodeStatePending,
			Needs:  slices.Clone(n.Needs),
			Writes: slices.Clone(n.Writes),
		})
		for _, need := range n.Needs {
			snap.Edges = append(snap.Edges, TopologyEdge{From: need, To: n.ID, Kind: "needs"})
		}
	}
	snap.D2Source = RenderTopologyD2(snap)
	return snap
}

func RenderTopologyD2(snap TopologySnapshot) string {
	var out strings.Builder
	out.WriteString("direction: right\n")
	for _, node := range snap.Nodes {
		label := fmt.Sprintf("%s (%s) [%s]", node.Label, cmp.Or(node.Role, "worker"), cmp.Or(node.State, nodeStatePending))
		out.WriteString(node.ID)
		out.WriteString(": ")
		out.WriteString(strconv.Quote(label))
		out.WriteByte('\n')
	}
	for _, edge := range snap.Edges {
		out.WriteString(edge.From)
		out.WriteString(" -> ")
		out.WriteString(edge.To)
		if edge.Kind != "" {
			out.WriteString(": ")
			out.WriteString(strconv.Quote(edge.Kind))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

type runState struct {
	mu       sync.Mutex
	plan     CompiledPlan
	spec     RunSpec
	leases   *LeaseTable
	snap     TopologySnapshot
	nodeIdx  map[string]int
	outputs  map[string]string
	done     map[string]bool
	finalOut string
}

type waveOutcome struct {
	node    Node
	output  WorkerOutput
	patch   []byte
	elapsed time.Duration
	err     error
}

func Run(ctx context.Context, plan CompiledPlan, spec RunSpec) (RunResult, error) {
	if err := Validate(plan.Graph); err != nil {
		return RunResult{}, err
	}
	if spec.Worker == nil {
		return RunResult{}, errors.New("orchestrate: worker function is required")
	}
	if graphHasWrites(plan.Graph) && spec.RepoDir == "" {
		return RunResult{}, fmt.Errorf("%w: RepoDir is required for writing nodes", ErrNotGitRepo)
	}
	st := newRunState(plan, spec)
	if err := st.executeWaves(ctx); err != nil {
		return st.result(), err
	}
	return st.result(), nil
}

func graphHasWrites(g Graph) bool {
	for _, n := range g.Nodes {
		if len(n.Writes) > 0 {
			return true
		}
	}
	return false
}

func newRunState(plan CompiledPlan, spec RunSpec) *runState {
	snap := plan.TopologySnapshot()
	idx := make(map[string]int, len(snap.Nodes))
	for i, n := range snap.Nodes {
		idx[n.ID] = i
	}
	leases := spec.Leases
	if leases == nil {
		leases = NewLeaseTable(plan.Lease)
	}
	return &runState{
		plan:    plan,
		spec:    spec,
		leases:  leases,
		snap:    snap,
		nodeIdx: idx,
		outputs: make(map[string]string, len(snap.Nodes)),
		done:    make(map[string]bool, len(snap.Nodes)),
	}
}

func (st *runState) result() RunResult {
	st.mu.Lock()
	defer st.mu.Unlock()
	return RunResult{
		Recipe:   st.plan.Recipe,
		Outputs:  maps.Clone(st.outputs),
		Final:    st.finalOut,
		Snapshot: st.snapshotLocked(),
	}
}

func (st *runState) snapshotLocked() TopologySnapshot {
	snap := st.snap
	snap.Nodes = slices.Clone(st.snap.Nodes)
	snap.Edges = slices.Clone(st.snap.Edges)
	snap.ActiveCount, snap.DoneCount, snap.FailedCount = countNodeStates(snap.Nodes)
	snap.D2Source = RenderTopologyD2(snap)
	return snap
}

func countNodeStates(nodes []TopologyNode) (active, done, failed int) {
	for _, n := range nodes {
		switch n.State {
		case nodeStateRunning:
			active++
		case nodeStateDone:
			done++
		case nodeStateFailed:
			failed++
		}
	}
	return active, done, failed
}

func (st *runState) emitSnapshot() {
	if st.spec.OnSnapshot == nil {
		return
	}
	st.mu.Lock()
	snap := st.snapshotLocked()
	st.mu.Unlock()
	st.spec.OnSnapshot(snap)
}

func (st *runState) executeWaves(ctx context.Context) error {
	for len(st.done) < len(st.plan.Graph.Nodes) {
		wave := st.nextReadyWave()
		if len(wave) == 0 {
			return errors.New("orchestrate: no runnable nodes remaining")
		}
		if err := st.runWave(ctx, wave); err != nil {
			return err
		}
	}
	return nil
}

func (st *runState) nextReadyWave() []Node {
	var wave []Node
	for _, node := range st.plan.Graph.Nodes {
		if st.done[node.ID] || !depsReady(node.Needs, st.done) {
			continue
		}
		wave = append(wave, node)
	}
	return wave
}

func depsReady(needs []string, done map[string]bool) bool {
	for _, need := range needs {
		if !done[need] {
			return false
		}
	}
	return true
}

func (st *runState) runWave(ctx context.Context, wave []Node) error {
	baseCommit, err := st.prepareWaveBase(ctx)
	if err != nil {
		return err
	}
	st.markNodes(wave, nodeStateRunning)
	st.emitSnapshot()
	outcomes := st.runWaveWorkers(ctx, wave, baseCommit)
	return st.settleWave(ctx, outcomes)
}

func (st *runState) prepareWaveBase(ctx context.Context) (string, error) {
	if st.spec.RepoDir == "" {
		return "", nil
	}
	tmpDir, err := os.MkdirTemp("", "dalgona-wave-*")
	if err != nil {
		return "", fmt.Errorf("orchestrate: create wave dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	return snapshotTreeCommit(ctx, st.spec.RepoDir, tmpDir)
}

func (st *runState) runWaveWorkers(ctx context.Context, wave []Node, baseCommit string) []waveOutcome {
	limit := st.spec.MaxParallel
	if limit <= 0 {
		limit = defaultParallel
	}
	sem := make(chan struct{}, min(limit, len(wave)))
	outcomes := make([]waveOutcome, len(wave))
	var wg sync.WaitGroup
	for i, node := range wave {
		wg.Add(1)
		go func(slot int, n Node) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			outcomes[slot] = st.runOneNode(ctx, n, baseCommit)
		}(i, node)
	}
	wg.Wait()
	return outcomes
}

func (st *runState) runOneNode(ctx context.Context, node Node, baseCommit string) waveOutcome {
	start := time.Now()
	releaseLease, err := st.acquireNodeLease(ctx, node.ID)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	defer releaseLease()
	workspace, cleanup, err := st.nodeWorkspace(ctx, node, baseCommit)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	defer cleanup()
	in := st.buildWorkerInput(node, workspace)
	out, err := st.spec.Worker(ctx, in)
	if err != nil {
		return st.failNodeOutcome(node, start, fmt.Errorf("orchestrate: node %s: %w", node.ID, err))
	}
	if len(node.Schema) > 0 && !OutputMatches(node.Schema, out.Text) {
		return st.failNodeOutcome(node, start, fmt.Errorf("graph: node %q output does not match its schema", node.ID))
	}
	patch, err := st.captureNodePatch(ctx, workspace, baseCommit, node)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	st.leases.ClearFailure(node.ID)
	return waveOutcome{node: node, output: out, patch: patch, elapsed: time.Since(start)}
}

func (st *runState) acquireNodeLease(ctx context.Context, nodeID string) (func(), error) {
	holder := "node:" + nodeID
	if err := st.leases.Claim(nodeID, holder, time.Now()); err != nil {
		return nil, err
	}
	hbCtx, cancelHB := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	interval := st.leases.policy.HeartbeatInterval
	if interval <= 0 {
		close(hbDone)
		return func() {
			cancelHB()
			st.leases.Release(nodeID, holder)
		}, nil
	}
	go func() {
		defer close(hbDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case now := <-ticker.C:
				_ = st.leases.Heartbeat(nodeID, holder, now)
			}
		}
	}()
	return func() {
		cancelHB()
		<-hbDone
		st.leases.Release(nodeID, holder)
	}, nil
}

func (st *runState) failNodeOutcome(node Node, start time.Time, err error) waveOutcome {
	if stagErr := st.leases.RecordFailure(node.ID, err.Error()); stagErr != nil {
		err = errors.Join(err, stagErr)
	}
	return waveOutcome{node: node, elapsed: time.Since(start), err: err}
}

func (st *runState) nodeWorkspace(ctx context.Context, node Node, baseCommit string) (string, func(), error) {
	if st.spec.RepoDir == "" {
		return "", func() {}, nil
	}
	tmpDir, err := os.MkdirTemp(st.spec.WorktreeRoot, "dalgona-wt-"+node.ID+"-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("orchestrate: create worktree dir: %w", err)
	}
	wtDir := filepath.Join(tmpDir, "tree")
	if err := createWorktree(ctx, st.spec.RepoDir, wtDir, baseCommit); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, err
	}
	return wtDir, func() {
		removeWorktree(st.spec.RepoDir, wtDir)
		_ = os.RemoveAll(tmpDir)
	}, nil
}

func (st *runState) captureNodePatch(ctx context.Context, wtDir, baseCommit string, node Node) ([]byte, error) {
	if st.spec.RepoDir == "" {
		return nil, nil
	}
	return captureWorktreePatch(ctx, wtDir, baseCommit, node)
}

func (st *runState) buildWorkerInput(node Node, workspace string) WorkerInput {
	st.mu.Lock()
	deps := make(map[string]string, len(node.Needs))
	for _, need := range node.Needs {
		deps[need] = st.outputs[need]
	}
	st.mu.Unlock()
	return WorkerInput{
		Node:      node,
		Prompt:    composeNodePrompt(node, deps),
		Workspace: workspace,
		DependsOn: deps,
		Postbox:   st.spec.Postbox,
	}
}

func composeNodePrompt(node Node, deps map[string]string) string {
	var b strings.Builder
	b.WriteString(node.Prompt)
	for _, need := range node.Needs {
		b.WriteString("\n\nResult of ")
		b.WriteString(need)
		b.WriteString(":\n")
		b.WriteString(boundedNeedText(deps[need], depOutputLimit))
	}
	return b.String()
}

func boundedNeedText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit]
}

func (st *runState) settleWave(ctx context.Context, outcomes []waveOutcome) error {
	var patches [][]byte
	var firstErr error
	for _, o := range outcomes {
		if o.err != nil {
			st.markFailed(o)
			if firstErr == nil {
				firstErr = o.err
			}
			continue
		}
		if len(o.patch) > 0 {
			patches = append(patches, o.patch)
		}
	}
	if firstErr != nil {
		st.emitSnapshot()
		return firstErr
	}
	if len(patches) > 0 {
		if err := ApplyPatchesAtomic(ctx, st.spec.RepoDir, patches); err != nil {
			st.markFailed(outcomes...)
			st.emitSnapshot()
			return err
		}
	}
	st.recordWaveSuccess(outcomes)
	st.emitSnapshot()
	return nil
}

func (st *runState) markNodes(nodes []Node, state string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, n := range nodes {
		st.snap.Nodes[st.nodeIdx[n.ID]].State = state
	}
}

func (st *runState) markFailed(outcomes ...waveOutcome) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, o := range outcomes {
		idx := st.nodeIdx[o.node.ID]
		st.snap.Nodes[idx].State = nodeStateFailed
		st.snap.Nodes[idx].DurationMs = o.elapsed.Milliseconds()
	}
}

func (st *runState) recordWaveSuccess(outcomes []waveOutcome) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, o := range outcomes {
		idx := st.nodeIdx[o.node.ID]
		st.snap.Nodes[idx].State = nodeStateDone
		st.snap.Nodes[idx].Model = o.output.Model
		st.snap.Nodes[idx].Summary = cmp.Or(o.output.Summary, o.output.Text)
		st.snap.Nodes[idx].DurationMs = o.elapsed.Milliseconds()
		st.outputs[o.node.ID] = o.output.Text
		st.done[o.node.ID] = true
		st.finalOut = o.output.Text
	}
}
