package scripthost

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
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
	DependsOn map[string]string
}

type WorkerOutput struct {
	Text    string
	Summary string
	Model   string
}

type WorkerFunc func(ctx context.Context, in WorkerInput) (WorkerOutput, error)

type RunSpec struct {
	RunID       string
	Args        jsontext.Value
	Worker      WorkerFunc
	Leases      *LeaseTable
	MaxParallel int
	OnSnapshot  func(agent.TopologySnapshot)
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
	if err := st.executeWaves(ctx); err != nil {
		return st.result(), err
	}
	return st.result(), nil
}

type runState struct {
	mu       sync.Mutex
	fx       *effects
	runID    string
	plan     CompiledPlan
	spec     RunSpec
	leases   *LeaseTable
	snap     agent.TopologySnapshot
	nodeIdx  map[string]int
	outputs  map[string]string
	done     map[string]bool
	finalOut string
	nextSlot int
}

type nodeOutcome struct {
	node    Node
	output  WorkerOutput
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

func (st *runState) snapshotLocked() agent.TopologySnapshot {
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
	st.markNodes(wave, nodeStateRunning)
	st.emitSnapshot()
	parallel, serial := st.partitionWave(wave)
	outcomes := make([]nodeOutcome, 0, len(wave))
	if len(parallel) > 0 {
		parallelOutcomes := st.runParallelNodes(ctx, parallel)
		if firstOutcomeError(parallelOutcomes) != nil {
			return st.settleWave(parallelOutcomes)
		}
		outcomes = append(outcomes, parallelOutcomes...)
	}
	if len(serial) > 0 {
		outcomes = append(outcomes, st.runSerialNodes(ctx, serial)...)
	}
	return st.settleWave(outcomes)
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

func (st *runState) runParallelNodes(ctx context.Context, items []scheduledNode) []nodeOutcome {
	limit := st.spec.MaxParallel
	if limit <= 0 {
		limit = defaultParallel
	}
	sem := make(chan struct{}, min(limit, len(items)))
	outcomes := make([]nodeOutcome, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Add(1)
		go func(idx int, work scheduledNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			outcomes[idx] = st.runOneNode(ctx, work)
		}(i, item)
	}
	wg.Wait()
	return outcomes
}

func (st *runState) runSerialNodes(ctx context.Context, items []scheduledNode) []nodeOutcome {
	outcomes := make([]nodeOutcome, 0, len(items))
	for _, item := range items {
		outcomes = append(outcomes, st.runOneNode(ctx, item))
	}
	return outcomes
}

func (st *runState) runOneNode(ctx context.Context, work scheduledNode) nodeOutcome {
	start := time.Now()
	releaseLease, err := st.acquireNodeLease(ctx, work.node.ID)
	if err != nil {
		return st.failNodeOutcome(work.node, start, err)
	}
	defer releaseLease()
	in := st.buildWorkerInput(work.node)
	out, err := st.invokeWorker(ctx, work, in)
	if err != nil {
		return st.failNodeOutcome(work.node, start, fmt.Errorf("scripthost: node %s: %w", work.node.ID, err))
	}
	if len(work.node.Schema) > 0 && !OutputMatches(work.node.Schema, out.Text) {
		return st.failNodeOutcome(work.node, start, fmt.Errorf("graph: node %q output does not match its schema", work.node.ID))
	}
	st.leases.ClearFailure(work.node.ID)
	return nodeOutcome{node: work.node, output: out, elapsed: time.Since(start)}
}

func (st *runState) invokeWorker(ctx context.Context, work scheduledNode, in WorkerInput) (WorkerOutput, error) {
	if st.spec.Worker != nil {
		return st.spec.Worker(ctx, in)
	}
	text, err := st.superviseChildNode(ctx, work, in.Prompt)
	if err != nil {
		return WorkerOutput{}, err
	}
	return WorkerOutput{Text: text}, nil
}

func (st *runState) superviseChildNode(ctx context.Context, work scheduledNode, prompt string) (string, error) {
	slot := script.Slot{
		Run:     st.runID,
		N:       work.slotN,
		Op:      "spawn",
		ArgsSHA: script.ArgsSHA(quoteJSON(work.node.ID + "\n" + prompt)),
	}
	req := agent.TaskRequest{Prompt: prompt, Model: work.node.Role, EditStyle: work.node.EditStyle}
	childID, err := superviseSpawn(ctx, st.fx, slot, req)
	if err != nil {
		return "", err
	}
	raw, err := st.fx.t.ChildText(ctx, childID)
	if err != nil {
		return "", err
	}
	return UnwrapYield(raw, work.node.Schema, work.node.ID)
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

func SuperviseYield(ctx context.Context, t *agent.Thread, id string, req agent.TaskRequest) (string, error) {
	childID, err := t.StartChild(ctx, id, req)
	if err != nil {
		return "", err
	}
	raw, err := t.ChildText(ctx, childID)
	if err != nil {
		return "", err
	}
	return UnwrapYield(raw, nil, "")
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
		return unwrapYieldData(raw, dataVal, schema, nodeID)
	}
	return raw, nil
}

func unwrapYieldData(raw string, dataVal, schema jsontext.Value, nodeID string) (string, error) {
	if len(schema) > 0 {
		if OutputMatches(schema, string(dataVal)) {
			return string(dataVal), nil
		}
		if OutputMatches(schema, raw) {
			return raw, nil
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

func (st *runState) failNodeOutcome(node Node, start time.Time, err error) nodeOutcome {
	if stagErr := st.leases.RecordFailure(node.ID, err.Error()); stagErr != nil {
		err = errors.Join(err, stagErr)
	}
	return nodeOutcome{node: node, elapsed: time.Since(start), err: err}
}

func (st *runState) buildWorkerInput(node Node) WorkerInput {
	st.mu.Lock()
	deps := make(map[string]string, len(node.Needs))
	for _, need := range node.Needs {
		deps[need] = st.outputs[need]
	}
	st.mu.Unlock()
	return WorkerInput{
		Node:      node,
		Prompt:    composeNodePrompt(node, deps),
		DependsOn: deps,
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

func (st *runState) settleWave(outcomes []nodeOutcome) error {
	var firstErr error
	for _, o := range outcomes {
		if o.err != nil {
			st.markFailed(o)
			if firstErr == nil {
				firstErr = o.err
			}
		}
	}
	if firstErr != nil {
		st.emitSnapshot()
		return firstErr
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

func (st *runState) markFailed(outcomes ...nodeOutcome) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, o := range outcomes {
		idx := st.nodeIdx[o.node.ID]
		st.snap.Nodes[idx].State = nodeStateFailed
		st.snap.Nodes[idx].DurationMs = o.elapsed.Milliseconds()
	}
}

func (st *runState) recordWaveSuccess(outcomes []nodeOutcome) {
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
