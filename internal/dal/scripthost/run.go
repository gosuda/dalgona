package scripthost

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/script"
)

const (
	defaultParallel  = 4
	depOutputLimit   = 16384
	nodeStateRunning = "running"
	nodeStateDone    = "done"
	nodeStateFailed  = "failed"
)

type WorkerInput struct {
	Node      Node
	Prompt    string
	Workspace string
	DependsOn map[string]string
}

type WorkerOutput struct {
	Text    string
	Summary string
	Model   string
}

type WorkerFunc func(ctx context.Context, in WorkerInput) (WorkerOutput, error)

type RunSpec struct {
	RunID        string
	RepoDir      string
	WorktreeRoot string
	Args         jsontext.Value
	Worker       WorkerFunc
	Leases       *LeaseTable
	MaxParallel  int
	OnSnapshot   func(agent.TopologySnapshot)
}

type RunResult struct {
	Recipe   string                 `json:"recipe"`
	Outputs  map[string]string      `json:"outputs"`
	Final    string                 `json:"final"`
	Snapshot agent.TopologySnapshot `json:"snapshot"`
}

func RunRecipe(ctx context.Context, t *agent.Thread, cfg Config, input CompileInput, spec RunSpec) (RunResult, error) {
	plan, err := Compile(input)
	if err != nil {
		return RunResult{}, err
	}
	return Run(ctx, t, cfg, plan, spec)
}

func Run(ctx context.Context, t *agent.Thread, cfg Config, plan CompiledPlan, spec RunSpec) (RunResult, error) {
	if err := Validate(plan.Graph); err != nil {
		return RunResult{}, err
	}
	if t == nil && spec.Worker == nil {
		return RunResult{}, errors.New("scripthost: thread or worker is required")
	}
	if spec.RepoDir == "" && t != nil && spec.Worker == nil && graphHasWrites(plan.Graph) {
		spec.RepoDir = t.Cwd()
	}
	if t == nil {
		return runPlanWaves(ctx, nil, "", plan, spec)
	}
	entry := cmp.Or(plan.Recipe, "graph")
	var result RunResult
	err := t.RunExternalTurn(ctx, "run "+entry, func(turnCtx context.Context) error {
		var execErr error
		result, execErr = runPlanWithScript(turnCtx, t, cfg, plan, spec)
		return execErr
	})
	return result, err
}

func runPlanWithScript(ctx context.Context, t *agent.Thread, cfg Config, plan CompiledPlan, spec RunSpec) (RunResult, error) {
	fx := NewEffects(t, cfg)
	source, err := json.Marshal(plan)
	if err != nil {
		return RunResult{}, fmt.Errorf("scripthost: encode plan: %w", err)
	}
	entry := cmp.Or(plan.Recipe, "graph")
	runID := cmp.Or(spec.RunID, fmt.Sprintf("run-%s-%d", entry, script.NewSeed()))
	start, cached, err := fx.Started(script.RunStart{
		ID:     runID,
		Source: source,
		Entry:  entry,
		Args:   orNull(spec.Args),
		Seed:   script.NewSeed(),
	})
	if err != nil {
		return RunResult{}, err
	}
	if cached != nil {
		return decodeCachedRunResult(*cached)
	}
	res, execErr := runPlanWaves(ctx, fx, start.ID, plan, spec)
	if compErr := completePlanScript(fx, start.ID, res, execErr); compErr != nil {
		return res, errors.Join(execErr, compErr)
	}
	return res, execErr
}

func decodeCachedRunResult(outcome script.Outcome) (RunResult, error) {
	if outcome.Status != script.StatusCompleted {
		return RunResult{}, errors.New(cmp.Or(outcome.Error.Message, string(outcome.Status)))
	}
	var res RunResult
	if err := json.Unmarshal(outcome.Value, &res); err != nil {
		return RunResult{}, fmt.Errorf("scripthost: decode cached run: %w", err)
	}
	return res, nil
}

func completePlanScript(fx *effects, runID string, res RunResult, execErr error) error {
	if execErr != nil {
		return fx.Completed(runID, script.Outcome{
			Status: script.StatusFailed,
			Error:  script.Failure{Message: execErr.Error()},
		})
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return fx.Completed(runID, script.Outcome{
			Status: script.StatusFailed,
			Error:  script.Failure{Message: err.Error()},
		})
	}
	return fx.Completed(runID, script.Outcome{
		Status: script.StatusCompleted,
		Value:  jsontext.Value(encoded),
	})
}

func runPlanWaves(ctx context.Context, fx *effects, runID string, plan CompiledPlan, spec RunSpec) (RunResult, error) {
	st := newRunState(fx, runID, plan, spec)
	if spec.RepoDir != "" && graphHasWrites(plan.Graph) {
		workspace, err := ResolveRecipeWorkspace(spec.RepoDir)
		if err != nil {
			return st.finish(err)
		}
		st.workspace = workspace
	}
	return st.finish(st.executeWaves(ctx))
}

type runState struct {
	fx          *effects
	runID       string
	plan        CompiledPlan
	spec        RunSpec
	leases      *LeaseTable
	snap        agent.TopologySnapshot
	nodeIdx     map[string]int
	outputs     map[string]string
	done        map[string]bool
	finalOut    string
	nextSlot    int
	workspace   RecipeWorkspace
	worktrees   []NodeWorktree
	waveApplied bool
}

type nodeOutcome struct {
	node    Node
	output  WorkerOutput
	patch   []byte
	elapsed time.Duration
	err     error
}

type scheduledNode struct {
	node  Node
	slotN int
}

func newRunState(fx *effects, runID string, plan CompiledPlan, spec RunSpec) *runState {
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
		fx:      fx,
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
		StopUnfinished(st.snap.Nodes)
		st.emitSnapshot()
	}
	return RunResult{
		Recipe:   st.plan.Recipe,
		Outputs:  st.outputs,
		Final:    st.finalOut,
		Snapshot: st.snapshot(),
	}, err
}

func StopUnfinished(nodes []agent.TopologyNode) {
	for i := range nodes {
		if nodes[i].State == nodeStateRunning || nodes[i].State == nodeStatePending {
			nodes[i].State = "stopped"
		}
	}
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
			return errors.New("scripthost: no runnable nodes remaining")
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
	defer st.removeWaveWorktrees()
	st.markNodes(wave, nodeStateRunning)
	st.emitSnapshot()
	parallel, serial := st.partitionWave(wave)
	outcomes := make([]nodeOutcome, 0, len(wave))
	if len(parallel) > 0 {
		parallelOutcomes := st.runParallelNodes(ctx, parallel)
		if ctx.Err() != nil || firstOutcomeError(parallelOutcomes) != nil {
			return st.settleWave(ctx, parallelOutcomes)
		}
		outcomes = append(outcomes, parallelOutcomes...)
	}
	if len(serial) > 0 {
		serialOutcomes, err := st.runSerialBatch(ctx, serial)
		if err != nil {
			return err
		}
		outcomes = append(outcomes, serialOutcomes...)
	}
	return st.settleWave(ctx, outcomes)
}

func (st *runState) runSerialBatch(ctx context.Context, serial []scheduledNode) ([]nodeOutcome, error) {
	if err := st.checkWaveApplied(); err != nil {
		return nil, err
	}
	if st.waveApplied {
		return st.runSerialNodes(ctx, serial, ""), nil
	}
	baseCommit, err := st.prepareWaveBase(ctx)
	if err != nil {
		return nil, err
	}
	return st.runSerialNodes(ctx, serial, baseCommit), nil
}

func (st *runState) prepareWaveBase(ctx context.Context) (string, error) {
	if st.spec.RepoDir == "" {
		return "", nil
	}
	tmpDir, err := os.MkdirTemp("", "dalgona-wave-*")
	if err != nil {
		return "", fmt.Errorf("scripthost: create wave dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	return SnapshotTreeCommit(ctx, st.workspace.Root, tmpDir)
}

func graphHasWrites(g Graph) bool {
	for _, n := range g.Nodes {
		if len(n.Writes) > 0 {
			return true
		}
	}
	return false
}

func firstOutcomeError(outcomes []nodeOutcome) error {
	for _, o := range outcomes {
		if o.err != nil {
			return o.err
		}
	}
	return nil
}

func (st *runState) partitionWave(wave []Node) (parallel, serial []scheduledNode) {
	for _, node := range wave {
		st.nextSlot++
		item := scheduledNode{node: node, slotN: st.nextSlot}
		if len(node.Writes) == 0 {
			parallel = append(parallel, item)
		} else {
			serial = append(serial, item)
		}
	}
	return parallel, serial
}

func RunWaveWorkers(ctx context.Context, count, limit int, run func(int)) {
	if limit <= 0 {
		limit = defaultParallel
	}
	width := min(limit, count)
	ready := make(chan int)
	var workers sync.WaitGroup
	workers.Add(width)
	for range width {
		go func() {
			defer workers.Done()
			for i := range ready {
				if ctx.Err() != nil {
					return
				}
				run(i)
			}
		}()
	}
	defer workers.Wait()
	defer close(ready)
	for i := range count {
		select {
		case <-ctx.Done():
			return
		case ready <- i:
		}
	}
}

func (st *runState) runParallelNodes(ctx context.Context, items []scheduledNode) []nodeOutcome {
	outcomes := make([]nodeOutcome, len(items))
	RunWaveWorkers(ctx, len(items), st.spec.MaxParallel, func(i int) {
		outcomes[i] = st.runOneNode(ctx, items[i], "")
	})
	return outcomes
}

func (st *runState) runSerialNodes(ctx context.Context, items []scheduledNode, baseCommit string) []nodeOutcome {
	outcomes := make([]nodeOutcome, 0, len(items))
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		outcomes = append(outcomes, st.runOneNode(ctx, item, baseCommit))
	}
	return outcomes
}

func (st *runState) runOneNode(ctx context.Context, work scheduledNode, baseCommit string) nodeOutcome {
	start := time.Now()
	releaseLease, err := st.acquireNodeLease(ctx, work.node.ID)
	if err != nil {
		return st.failNodeOutcome(ctx, work.node, start, err)
	}
	defer releaseLease()
	wt, err := st.nodeWorktree(ctx, work, baseCommit)
	if err != nil {
		return st.failNodeOutcome(ctx, work.node, start, err)
	}
	out, patch, err := st.executeNode(ctx, work, wt)
	if err != nil {
		return st.failNodeOutcome(ctx, work.node, start, err)
	}
	st.leases.ClearFailure(work.node.ID)
	return nodeOutcome{node: work.node, output: out, patch: patch, elapsed: time.Since(start)}
}

func (st *runState) executeNode(ctx context.Context, work scheduledNode, wt NodeWorktree) (WorkerOutput, []byte, error) {
	in := work.node.WorkerInput(wt.Workspace(st.workspace), st.outputs)
	out, err := st.invokeWorker(ctx, work, in)
	if err != nil {
		return WorkerOutput{}, nil, fmt.Errorf("scripthost: node %s: %w", work.node.ID, err)
	}
	if cause := context.Cause(ctx); cause != nil {
		return WorkerOutput{}, nil, cause
	}
	if len(work.node.Schema) > 0 && !OutputMatches(work.node.Schema, out.Text) {
		return WorkerOutput{}, nil, fmt.Errorf("graph: node %q output does not match its schema", work.node.ID)
	}
	if wt.Dir == "" {
		return out, nil, nil
	}
	patch, err := wt.CapturePatch(ctx, st.workspace, work.node)
	if err != nil {
		return WorkerOutput{}, nil, err
	}
	return out, patch, nil
}

func (st *runState) invokeWorker(ctx context.Context, work scheduledNode, in WorkerInput) (WorkerOutput, error) {
	if err := context.Cause(ctx); err != nil {
		return WorkerOutput{}, err
	}
	if st.spec.Worker != nil {
		return st.spec.Worker(ctx, in)
	}
	text, err := st.superviseChildNode(ctx, work, in)
	if err != nil {
		return WorkerOutput{}, err
	}
	return WorkerOutput{Text: text}, nil
}

func (st *runState) superviseChildNode(ctx context.Context, work scheduledNode, in WorkerInput) (string, error) {
	slot := script.Slot{
		Run:     st.runID,
		N:       work.slotN,
		Op:      "spawn",
		ArgsSHA: script.ArgsSHA(quoteJSON(work.node.ID + "\n" + in.Prompt)),
	}
	req := agent.TaskRequest{
		Prompt:    in.Prompt,
		Cwd:       in.Workspace,
		EditStyle: work.node.EditStyle,
		ReadOnly:  len(work.node.Writes) == 0,
	}
	if role := work.node.Role; config.ValidPresetRole(role) || strings.Contains(role, "/") {
		req.Model = role
	}
	if len(work.node.Writes) > 0 && st.waveApplied {
		if _, ok := st.fx.Lookup(slot.Run, slot.N); !ok {
			return "", fmt.Errorf("scripthost: missing spawn effect for applied node %s", work.node.ID)
		}
	}
	childID, err := superviseSpawn(ctx, st.fx, slot, req)
	if err != nil {
		return "", err
	}
	return nodeOutput(ctx, st.fx.t, childID, work.node)
}

func superviseSpawn(ctx context.Context, fx *effects, slot script.Slot, req agent.TaskRequest) (string, error) {
	if rec, ok := fx.Lookup(slot.Run, slot.N); ok {
		return recordedChildID(rec, slot)
	}
	childID, err := fx.t.StartChild(ctx, callID(slot.Run, slot.N), req)
	if err != nil {
		return "", err
	}
	if err := fx.Record(slot, quoteJSON(childID)); err != nil {
		if ctx.Err() != nil {
			fx.t.StopChild(childID)
		}
		return "", err
	}
	return childID, nil
}

func recordedChildID(rec script.Recorded, slot script.Slot) (string, error) {
	if rec.Op != slot.Op || rec.ArgsSHA != slot.ArgsSHA {
		return "", fmt.Errorf("scripthost: nondeterminism at node effect %d", slot.N)
	}
	if rec.Interrupted {
		return "", fmt.Errorf("scripthost: node effect %d was interrupted", slot.N)
	}
	if rec.Error != "" {
		return "", errors.New(rec.Error)
	}
	return decodeJSONString(rec.Result)
}

func SuperviseYield(ctx context.Context, t *agent.Thread, id string, req agent.TaskRequest, node Node) (string, error) {
	childID, err := t.StartChild(ctx, id, req)
	if err != nil {
		return "", err
	}
	return nodeOutput(ctx, t, childID, node)
}

func nodeOutput(ctx context.Context, t *agent.Thread, childID string, node Node) (string, error) {
	raw, yielded, err := t.ChildOutput(ctx, childID)
	if err != nil {
		if ctx.Err() != nil {
			t.StopChild(childID)
		}
		return "", err
	}
	if !yielded {
		return raw, nil
	}
	return UnwrapYield(raw, node.Schema, node.ID)
}

func UnwrapYield(raw string, schema jsontext.Value, nodeID string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return raw, nil
	}
	fields, err := decodeMemberFields(jsontext.Value(trimmed), anyMember)
	if err != nil || len(fields) != 1 {
		return raw, nil
	}
	if errVal, hasErr := fields["error"]; hasErr {
		msg, strErr := decodeJSONString(errVal)
		if strErr == nil {
			return "", errors.New(msg)
		}
	}
	if dataVal, hasData := fields["data"]; hasData {
		return unwrapYieldData(dataVal, schema, nodeID)
	}
	return raw, nil
}

func unwrapYieldData(dataVal, schema jsontext.Value, nodeID string) (string, error) {
	if len(schema) > 0 {
		if OutputMatches(schema, string(dataVal)) {
			return string(dataVal), nil
		}
		return "", fmt.Errorf("graph: node %q output does not match its schema", nodeID)
	}
	if bytes.HasPrefix(dataVal, []byte{'"'}) {
		if unquoted, err := decodeJSONString(dataVal); err == nil {
			return unquoted, nil
		}
	}
	return string(dataVal), nil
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
	go runLeaseHeartbeat(hbCtx, hbDone, st.leases, nodeID, interval)
	return func() {
		cancelHB()
		<-hbDone
		st.leases.Release(nodeID, holder)
	}, nil
}

func runLeaseHeartbeat(ctx context.Context, done chan<- struct{}, leases *LeaseTable, nodeID string, interval time.Duration) {
	defer close(done)
	holder := "node:" + nodeID
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			_ = leases.Heartbeat(nodeID, holder, now)
		}
	}
}

func (t *LeaseTable) NodeFailure(ctx context.Context, id string, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		if errors.Is(err, cause) {
			return err
		}
		if errors.Is(err, ctx.Err()) {
			return errors.Join(err, cause)
		}
	}
	if repeated := t.RecordFailure(id, err.Error()); repeated != nil {
		return errors.Join(err, repeated)
	}
	return err
}

func (st *runState) failNodeOutcome(ctx context.Context, node Node, start time.Time, err error) nodeOutcome {
	return nodeOutcome{node: node, elapsed: time.Since(start), err: st.leases.NodeFailure(ctx, node.ID, err)}
}

func (node Node) WorkerInput(workspace string, outputs map[string]string) WorkerInput {
	deps := make(map[string]string, len(node.Needs))
	var b strings.Builder
	b.WriteString(node.Prompt)
	for _, need := range node.Needs {
		text := outputs[need]
		deps[need] = text
		b.WriteString("\n\nResult of ")
		b.WriteString(need)
		b.WriteString(":\n")
		b.WriteString(dependencyPrefix(text))
	}
	return WorkerInput{Node: node, Prompt: b.String(), Workspace: workspace, DependsOn: deps}
}

func dependencyPrefix(text string) string {
	if len(text) <= depOutputLimit {
		return text
	}
	end := depOutputLimit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func (st *runState) settleWave(ctx context.Context, outcomes []nodeOutcome) error {
	patches, firstErr := st.collectWaveResults(outcomes)
	if firstErr != nil {
		return firstErr
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if len(patches) > 0 {
		if err := ApplyPatchesAtomic(ctx, st.workspace.Root, patches); err != nil {
			st.markFailed(outcomes...)
			return err
		}
	}
	if len(st.worktrees) != 0 && st.fx != nil && st.spec.Worker == nil {
		if err := st.fx.Record(st.appliedSlot(), jsontext.Value("true")); err != nil {
			st.worktrees = nil
			return err
		}
	}
	st.recordWaveSuccess(outcomes)
	st.emitSnapshot()
	return nil
}

func (st *runState) collectWaveResults(outcomes []nodeOutcome) ([][]byte, error) {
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
	return patches, firstErr
}

func (st *runState) markNodes(nodes []Node, state string) {
	for _, n := range nodes {
		st.snap.Nodes[st.nodeIdx[n.ID]].State = state
	}
}

func (st *runState) markFailed(outcomes ...nodeOutcome) {
	for _, o := range outcomes {
		idx := st.nodeIdx[o.node.ID]
		st.snap.Nodes[idx].State = nodeStateFailed
		st.snap.Nodes[idx].DurationMs = o.elapsed.Milliseconds()
	}
}

func (st *runState) recordWaveSuccess(outcomes []nodeOutcome) {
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
