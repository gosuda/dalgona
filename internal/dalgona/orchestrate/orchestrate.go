package orchestrate

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	corescripthost "github.com/gosuda/dalgona/internal/dal/scripthost"
)

const (
	defaultParallel  = 4
	nodeStatePending = "pending"
	nodeStateRunning = "running"
	nodeStateDone    = "done"
	nodeStateFailed  = "failed"
	depOutputLimit   = 16384
)

type (
	Graph        = corescripthost.Graph
	Node         = corescripthost.Node
	SliceSpec    = corescripthost.SliceSpec
	CompileInput = corescripthost.CompileInput
	CompiledPlan = corescripthost.CompiledPlan
	LeasePolicy  = corescripthost.LeasePolicy
	LeaseTable   = corescripthost.LeaseTable

	TopologyNode     = agent.TopologyNode
	TopologyEdge     = agent.TopologyEdge
	TopologySnapshot = agent.TopologySnapshot
)

var (
	ErrLeaseHeld  = corescripthost.ErrLeaseHeld
	ErrStagnation = corescripthost.ErrStagnation
)

func BuiltinRecipes() []string { return corescripthost.BuiltinRecipes() }

func RecipeSource(name string) ([]byte, error) { return corescripthost.RecipeSource(name) }

func Parse(raw jsontext.Value) (Graph, error) { return corescripthost.Parse(raw) }

func Validate(value Graph) error { return corescripthost.Validate(value) }

func Compile(input CompileInput) (CompiledPlan, error) { return corescripthost.Compile(input) }

func NewLeaseTable(policy LeasePolicy) *LeaseTable { return corescripthost.NewLeaseTable(policy) }

func ClaimedByWrites(writes []string, relPath string) bool {
	return corescripthost.ClaimedByWrites(writes, relPath)
}

func ClaimMatches(claim, relPath string) bool { return corescripthost.ClaimMatches(claim, relPath) }

func OutputMatches(schema jsontext.Value, output string) bool {
	return corescripthost.OutputMatches(schema, output)
}

func RenderTopologyD2(snap TopologySnapshot) string { return agent.RenderTopologyD2(snap) }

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
	RepoDir         string
	WorktreeRoot    string
	SharedWorkspace bool
	Worker          WorkerFunc
	BeforeNode      func(ctx context.Context, node Node) error
	AfterNode       func(ctx context.Context, node Node, out WorkerOutput, err error) error
	Postbox         *Postbox
	Leases          *LeaseTable
	MaxParallel     int
	OnSnapshot      func(TopologySnapshot)
}

type RunResult struct {
	Recipe   string
	Outputs  map[string]string
	Final    string
	Snapshot TopologySnapshot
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
	if !spec.SharedWorkspace && graphHasWrites(plan.Graph) && spec.RepoDir == "" {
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
	snap := st.snap.Clone()
	snap.ActiveCount, snap.DoneCount, snap.FailedCount = agent.CountTopologyNodes(snap.Nodes)
	snap.D2Source = agent.RenderTopologyD2(snap)
	return snap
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
		if st.spec.SharedWorkspace && len(wave) > 1 {
			wave = wave[:1]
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
	if st.spec.SharedWorkspace || st.spec.RepoDir == "" {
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
	if st.spec.SharedWorkspace {
		outcomes := make([]waveOutcome, len(wave))
		for i, node := range wave {
			outcomes[i] = st.runOneNode(ctx, node, baseCommit)
		}
		return outcomes
	}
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
	if st.spec.BeforeNode != nil {
		if beforeErr := st.spec.BeforeNode(ctx, node); beforeErr != nil {
			return st.failNodeOutcome(node, start, beforeErr)
		}
	}
	workspace, cleanup, err := st.nodeWorkspace(ctx, node, baseCommit)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	defer cleanup()
	out, err := st.executeNodeWorker(ctx, node, workspace)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	patch, err := st.captureNodePatch(ctx, workspace, baseCommit, node)
	if err != nil {
		return st.failNodeOutcome(node, start, err)
	}
	st.leases.ClearFailure(node.ID)
	return waveOutcome{node: node, output: out, patch: patch, elapsed: time.Since(start)}
}

func (st *runState) executeNodeWorker(ctx context.Context, node Node, workspace string) (WorkerOutput, error) {
	out, err := st.spec.Worker(ctx, st.buildWorkerInput(node, workspace))
	if err != nil {
		err = fmt.Errorf("orchestrate: node %s: %w", node.ID, err)
	} else if len(node.Schema) > 0 && !OutputMatches(node.Schema, out.Text) {
		err = fmt.Errorf("graph: node %q output does not match its schema", node.ID)
	}
	if st.spec.AfterNode != nil {
		if afterErr := st.spec.AfterNode(ctx, node, out, err); err == nil && afterErr != nil {
			err = afterErr
		}
	}
	return out, err
}

func (st *runState) acquireNodeLease(ctx context.Context, nodeID string) (func(), error) {
	holder := "node:" + nodeID
	if err := st.leases.Claim(nodeID, holder, time.Now()); err != nil {
		return nil, err
	}
	hbCtx, cancelHB := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	interval := st.leases.Policy().HeartbeatInterval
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
	if st.spec.SharedWorkspace {
		return st.spec.RepoDir, func() {}, nil
	}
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
	if st.spec.SharedWorkspace || st.spec.RepoDir == "" {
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
