package orchestrate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	corescripthost "github.com/gosuda/dalgona/internal/dal/scripthost"
)

const (
	nodeStateRunning = "running"
	nodeStateDone    = "done"
	nodeStateFailed  = "failed"
)

type WorkerInput struct {
	RunID     string
	Node      corescripthost.Node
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
	RunID           string
	RepoDir         string
	WorktreeRoot    string
	SharedWorkspace bool
	AllowNonGit     bool
	Worker          WorkerFunc
	BeforeNode      func(ctx context.Context, node corescripthost.Node) error
	AfterNode       func(ctx context.Context, node corescripthost.Node, out WorkerOutput, err error) error
	Postbox         *Postbox
	Leases          *corescripthost.LeaseTable
	MaxParallel     int
	OnSnapshot      func(agent.TopologySnapshot)
}

type RunResult struct {
	Recipe   string
	Outputs  map[string]string
	Final    string
	Snapshot agent.TopologySnapshot
}

type runState struct {
	runID     string
	plan      corescripthost.CompiledPlan
	spec      RunSpec
	workspace corescripthost.RecipeWorkspace
	leases    *corescripthost.LeaseTable
	snap      agent.TopologySnapshot
	nodeIdx   map[string]int
	outputs   map[string]string
	done      map[string]bool
	finalOut  string
}

type waveOutcome struct {
	node    corescripthost.Node
	output  WorkerOutput
	patch   []byte
	elapsed time.Duration
	err     error
}

func Run(ctx context.Context, plan corescripthost.CompiledPlan, spec RunSpec) (RunResult, error) {
	if err := corescripthost.Validate(plan.Graph); err != nil {
		return RunResult{}, err
	}
	if spec.Worker == nil {
		return RunResult{}, errors.New("orchestrate: worker function is required")
	}
	st := newRunState(plan, spec)
	if err := st.resolveWorkspace(); err != nil {
		return RunResult{}, err
	}
	return st.finish(st.executeWaves(ctx))
}

func (st *runState) resolveWorkspace() error {
	spec := st.spec
	if spec.SharedWorkspace {
		return nil
	}
	if spec.RepoDir == "" {
		if graphHasWrites(st.plan.Graph) {
			return fmt.Errorf("%w: RepoDir is required for writing nodes", corescripthost.ErrNotGitRepo)
		}
		return nil
	}
	workspace, err := corescripthost.ResolveRecipeWorkspace(spec.RepoDir)
	if spec.AllowNonGit && errors.Is(err, corescripthost.ErrNotGitRepo) && !graphHasWrites(st.plan.Graph) {
		st.spec.SharedWorkspace = true
		return nil
	}
	st.workspace = workspace
	return err
}

func graphHasWrites(g corescripthost.Graph) bool {
	for _, n := range g.Nodes {
		if len(n.Writes) > 0 {
			return true
		}
	}
	return false
}

func newRunState(plan corescripthost.CompiledPlan, spec RunSpec) *runState {
	snap := plan.TopologySnapshot()
	idx := make(map[string]int, len(snap.Nodes))
	for i, n := range snap.Nodes {
		idx[n.ID] = i
	}
	leases := spec.Leases
	if leases == nil {
		leases = corescripthost.NewLeaseTable(plan.Lease)
	}
	runID := cmp.Or(spec.RunID, fmt.Sprintf("run-%s-%d", cmp.Or(plan.Recipe, "graph"), time.Now().UnixNano()))
	return &runState{
		runID:   runID,
		plan:    plan,
		spec:    spec,
		leases:  leases,
		snap:    snap,
		nodeIdx: idx,
		outputs: make(map[string]string, len(snap.Nodes)),
		done:    make(map[string]bool, len(snap.Nodes)),
	}
}

func (st *runState) finish(err error) (RunResult, error) {
	if err != nil {
		corescripthost.StopUnfinished(st.snap.Nodes)
		st.emitSnapshot()
	}
	return RunResult{
		Recipe:   st.plan.Recipe,
		Outputs:  st.outputs,
		Final:    st.finalOut,
		Snapshot: st.snapshot(),
	}, err
}

func (st *runState) snapshot() agent.TopologySnapshot {
	snap := st.snap.Clone()
	snap.ActiveCount, snap.DoneCount, snap.FailedCount = agent.CountTopologyNodes(snap.Nodes)
	snap.D2Source = agent.RenderTopologyD2(snap)
	return snap
}

func (st *runState) emitSnapshot() {
	if st.spec.OnSnapshot != nil {
		st.spec.OnSnapshot(st.snapshot())
	}
}

func (st *runState) executeWaves(ctx context.Context) error {
	for len(st.done) < len(st.plan.Graph.Nodes) {
		if err := context.Cause(ctx); err != nil {
			return err
		}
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

func (st *runState) nextReadyWave() []corescripthost.Node {
	var wave []corescripthost.Node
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

func (st *runState) runWave(ctx context.Context, wave []corescripthost.Node) error {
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
	return corescripthost.SnapshotTreeCommit(ctx, st.workspace.Root, tmpDir)
}

func (st *runState) runWaveWorkers(ctx context.Context, wave []corescripthost.Node, baseCommit string) []waveOutcome {
	outcomes := make([]waveOutcome, len(wave))
	run := func(i int) {
		outcomes[i] = st.runOneNode(ctx, wave[i], baseCommit)
	}
	if st.spec.SharedWorkspace {
		for i := range wave {
			if ctx.Err() != nil {
				break
			}
			run(i)
		}
		return outcomes
	}
	corescripthost.RunWaveWorkers(ctx, len(wave), st.spec.MaxParallel, run)
	return outcomes
}

func (st *runState) runOneNode(ctx context.Context, node corescripthost.Node, baseCommit string) waveOutcome {
	start := time.Now()
	releaseLease, err := st.acquireNodeLease(ctx, node.ID)
	if err != nil {
		return st.failNodeOutcome(ctx, node, start, err)
	}
	defer releaseLease()
	if st.spec.BeforeNode != nil {
		if beforeErr := st.spec.BeforeNode(ctx, node); beforeErr != nil {
			return st.failNodeOutcome(ctx, node, start, beforeErr)
		}
	}
	if ctx.Err() != nil {
		return waveOutcome{node: node}
	}
	out, patch, err := st.runInWorkspace(ctx, node, baseCommit)
	if err != nil {
		return st.failNodeOutcome(ctx, node, start, err)
	}
	st.leases.ClearFailure(node.ID)
	return waveOutcome{node: node, output: out, patch: patch, elapsed: time.Since(start)}
}

func (st *runState) runInWorkspace(ctx context.Context, node corescripthost.Node, baseCommit string) (WorkerOutput, []byte, error) {
	if st.workspace.Root == "" {
		out, err := st.executeNodeWorker(ctx, node, st.spec.RepoDir)
		return out, nil, err
	}
	wt, err := st.workspace.CreateNodeWorktree(ctx, st.spec.WorktreeRoot, node.ID, baseCommit)
	if err != nil {
		return WorkerOutput{}, nil, err
	}
	defer wt.Remove(st.workspace)
	out, err := st.executeNodeWorker(ctx, node, wt.Workspace(st.workspace))
	if err != nil {
		return WorkerOutput{}, nil, err
	}
	patch, err := wt.CapturePatch(ctx, st.workspace, node)
	return out, patch, err
}

func (st *runState) executeNodeWorker(ctx context.Context, node corescripthost.Node, workspace string) (WorkerOutput, error) {
	if err := context.Cause(ctx); err != nil {
		return WorkerOutput{}, err
	}
	out, err := st.spec.Worker(ctx, st.buildWorkerInput(node, workspace))
	if err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		err = fmt.Errorf("orchestrate: node %s: %w", node.ID, err)
	} else if len(node.Schema) > 0 && !corescripthost.OutputMatches(node.Schema, out.Text) {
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

func (st *runState) failNodeOutcome(ctx context.Context, node corescripthost.Node, start time.Time, err error) waveOutcome {
	return waveOutcome{node: node, elapsed: time.Since(start), err: st.leases.NodeFailure(ctx, node.ID, err)}
}

func (st *runState) buildWorkerInput(node corescripthost.Node, workspace string) WorkerInput {
	in := node.WorkerInput(workspace, st.outputs)
	return WorkerInput{
		RunID:     st.runID,
		Node:      node,
		Prompt:    in.Prompt,
		Workspace: workspace,
		DependsOn: in.DependsOn,
		Postbox:   st.spec.Postbox,
	}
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
		return firstErr
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if len(patches) > 0 {
		if err := corescripthost.ApplyPatchesAtomic(ctx, st.workspace.Root, patches); err != nil {
			st.markFailed(outcomes...)
			return err
		}
	}
	st.recordWaveSuccess(outcomes)
	st.emitSnapshot()
	return nil
}

func (st *runState) markNodes(nodes []corescripthost.Node, state string) {
	for _, n := range nodes {
		st.snap.Nodes[st.nodeIdx[n.ID]].State = state
	}
}

func (st *runState) markFailed(outcomes ...waveOutcome) {
	for _, o := range outcomes {
		idx := st.nodeIdx[o.node.ID]
		st.snap.Nodes[idx].State = nodeStateFailed
		st.snap.Nodes[idx].DurationMs = o.elapsed.Milliseconds()
	}
}

func (st *runState) recordWaveSuccess(outcomes []waveOutcome) {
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
