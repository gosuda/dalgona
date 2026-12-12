package daltoki

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

var (
	errSchedulerClosed = errors.New("daltoki: graph scheduler is closed")
	errJobBudget       = errors.New("daltoki: job budget exhausted")
	errHostDetached    = errors.New("daltoki: agent host is not attached")
)

type GraphScheduler interface {
	Attach(host *agent.Host)
	Run(ctx context.Context, run GraphRun) (GraphResult, error)
	CancelAll(ctx context.Context) error
}

type GraphRun struct {
	JobID              string
	Graph              scripthost.Graph
	Workspace          string
	Model              string
	Limit              Usage
	Spent              Usage
	UntrustedWorkspace bool
	Thread             func(ctx context.Context, node, thread string) error
	Changes            func(ctx context.Context, dir string) (map[string]string, error)
}

type GraphResult struct {
	Outputs map[string]string
	Final   string
	Usage   Usage
}

type NodeRun struct {
	Node               scripthost.Node
	Prompt             string
	Workspace          string
	Model              string
	Remaining          Usage
	UntrustedWorkspace bool
	Started            func(ctx context.Context, thread string) error
}

type NodeResult struct {
	Text  string
	Usage Usage
}

type NodeRunner interface {
	RunNode(ctx context.Context, host *agent.Host, run NodeRun) (NodeResult, error)
}

type Scheduler struct {
	nodes  NodeRunner
	mu     sync.Mutex
	host   *agent.Host
	runs   map[string]context.CancelFunc
	closed bool
}

func NewScheduler(nodes NodeRunner) *Scheduler {
	return &Scheduler{nodes: nodes, runs: map[string]context.CancelFunc{}}
}

func (s *Scheduler) Attach(host *agent.Host) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.host = host
}

func (s *Scheduler) CancelAll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, cancel := range s.runs {
		cancel()
	}
	return ctx.Err()
}

func (s *Scheduler) begin(ctx context.Context, jobID string) (context.Context, *agent.Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, errSchedulerClosed
	}
	if _, running := s.runs[jobID]; running {
		return nil, nil, fmt.Errorf("daltoki: job %s already runs a graph", jobID)
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.runs[jobID] = cancel
	return runCtx, s.host, nil
}

func (s *Scheduler) end(jobID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel, ok := s.runs[jobID]; ok {
		cancel()
		delete(s.runs, jobID)
	}
}

func (s *Scheduler) Run(ctx context.Context, run GraphRun) (GraphResult, error) {
	result := GraphResult{Outputs: map[string]string{}, Usage: run.Spent}
	if err := scripthost.Validate(run.Graph); err != nil {
		return result, err
	}
	runCtx, host, err := s.begin(ctx, run.JobID)
	if err != nil {
		return result, err
	}
	defer s.end(run.JobID)
	runner := &graphRunner{
		scheduler: s,
		host:      host,
		run:       run,
		result:    &result,
		before:    map[string]map[string]string{},
	}
	res, err := orchestrate.Run(runCtx, scripthost.CompiledPlan{Recipe: "daltoki", Graph: run.Graph}, orchestrate.RunSpec{
		RepoDir:         run.Workspace,
		SharedWorkspace: true,
		BeforeNode:      runner.beforeNode,
		Worker:          runner.runNode,
		AfterNode:       runner.afterNode,
	})
	if res.Outputs != nil {
		result.Outputs = res.Outputs
	}
	result.Final = res.Final
	return result, err
}

type graphRunner struct {
	scheduler *Scheduler
	host      *agent.Host
	run       GraphRun
	result    *GraphResult
	before    map[string]map[string]string
}

func (g *graphRunner) remainingBudget() Usage {
	return Usage{
		Tokens:        g.run.Limit.Tokens - g.result.Usage.Tokens,
		CostUSDMicros: g.run.Limit.CostUSDMicros - g.result.Usage.CostUSDMicros,
	}
}

func (g *graphRunner) beforeNode(ctx context.Context, node scripthost.Node) error {
	remaining := g.remainingBudget()
	if remaining.Tokens <= 0 || remaining.CostUSDMicros <= 0 {
		return errJobBudget
	}
	if err := checkClaims(g.run.Workspace, node); err != nil {
		return err
	}
	before, err := g.run.Changes(ctx, g.run.Workspace)
	if err != nil {
		return err
	}
	g.before[node.ID] = before
	return nil
}

func (g *graphRunner) runNode(ctx context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
	out, err := g.scheduler.nodes.RunNode(ctx, g.host, NodeRun{
		Node:               in.Node,
		Prompt:             in.Prompt,
		Workspace:          in.Workspace,
		Model:              g.run.Model,
		Remaining:          g.remainingBudget(),
		UntrustedWorkspace: g.run.UntrustedWorkspace,
		Started:            func(ctx context.Context, thread string) error { return g.run.Thread(ctx, in.Node.ID, thread) },
	})
	g.result.Usage = g.result.Usage.plus(out.Usage)
	if err != nil {
		return orchestrate.WorkerOutput{}, err
	}
	return orchestrate.WorkerOutput{Text: out.Text}, nil
}

func (g *graphRunner) afterNode(ctx context.Context, node scripthost.Node, out orchestrate.WorkerOutput, err error) error {
	if err != nil {
		return err
	}
	if !g.result.Usage.within(g.run.Limit) {
		return errJobBudget
	}
	return acceptNode(ctx, g.run, node, g.before[node.ID])
}

func acceptNode(ctx context.Context, run GraphRun, node scripthost.Node, before map[string]string) error {
	after, err := run.Changes(ctx, run.Workspace)
	if err != nil {
		return err
	}
	changed := diffChangedPaths(before, after)
	if wfPath, touched := workflowChange(changed); touched {
		return fmt.Errorf("daltoki: fix changes workflow file %s", wfPath)
	}
	if path, outside := outsideClaims(node.Writes, changed); outside {
		return fmt.Errorf("graph: node %q wrote outside its claims at %q", node.ID, path)
	}
	return checkClaims(run.Workspace, node)
}

func diffChangedPaths(before, after map[string]string) map[string]string {
	changed := map[string]string{}
	for path, digest := range after {
		if before[path] != digest {
			changed[path] = digest
		}
	}
	for path := range before {
		if _, kept := after[path]; !kept {
			changed[path] = deletedDigest
		}
	}
	return changed
}

func outsideClaims(writes []string, changed map[string]string) (string, bool) {
	for _, path := range slices.Sorted(maps.Keys(changed)) {
		if !scripthost.ClaimedByWrites(writes, path) {
			return path, true
		}
	}
	return "", false
}

func checkClaims(workspace string, node scripthost.Node) error {
	root := ""
	for _, claim := range node.Writes {
		if claim == "." {
			continue
		}
		if root == "" {
			canonical, err := filepath.EvalSymlinks(workspace)
			if err != nil {
				return fmt.Errorf("daltoki: resolve workspace: %w", err)
			}
			root = canonical
		}
		if !staysInside(root, claim) {
			return fmt.Errorf("graph: node %q has invalid write path %q", node.ID, claim)
		}
	}
	return nil
}

func staysInside(root, claim string) bool {
	for path := filepath.Join(root, filepath.FromSlash(claim)); path != root; path = filepath.Dir(path) {
		_, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return false
		}
		resolved, err := filepath.EvalSymlinks(path)
		return err == nil && strings.HasPrefix(resolved, root+string(filepath.Separator))
	}
	return true
}

type HostNodes struct{}

func nodeThreadSpec(run NodeRun) agent.ThreadSpec {
	return agent.ThreadSpec{
		Cwd: run.Workspace, Model: run.Model, Approval: config.ApprovalAuto, Sandbox: config.SandboxWorkspaceWrite,
		ReadOnly: len(run.Node.Writes) == 0, UntrustedWorkspace: run.UntrustedWorkspace || run.Node.ID == tasteReviewNodeID,
		DisableThreadSearch: true, Profile: run.Node.EditStyle,
	}
}

func (HostNodes) RunNode(ctx context.Context, host *agent.Host, run NodeRun) (NodeResult, error) {
	if host == nil {
		return NodeResult{}, errHostDetached
	}
	thread, err := host.Start(ctx, nodeThreadSpec(run))
	if err != nil {
		return NodeResult{}, fmt.Errorf("start thread: %w", err)
	}
	defer func() { _ = thread.Close() }()
	if startErr := run.Started(ctx, thread.ID()); startErr != nil {
		return NodeResult{}, startErr
	}
	_, state, err := thread.Records()
	if err != nil {
		return NodeResult{}, fmt.Errorf("read thread: %w", err)
	}
	price, priced := host.PriceOf(state.Model)
	if !priced {
		return NodeResult{}, fmt.Errorf("model %s has no price, so its cost budget cannot be enforced", state.Model)
	}
	meter := nodeMeter{price: price, limit: run.Remaining}
	runErr := meter.await(ctx, thread, run.Prompt)
	text, usage, readErr := nodeOutcome(thread, price)
	return NodeResult{Text: text, Usage: usage}, errors.Join(runErr, readErr)
}

type nodeMeter struct {
	price model.Price
	limit Usage
	used  Usage
}

func usageOf(price model.Price, usage event.Usage) Usage {
	counts := model.TokenCounts{Input: usage.Input, Output: usage.Output, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite}
	tokens := int64(usage.Input) + int64(usage.Output) + int64(usage.CacheRead) + int64(usage.CacheWrite)
	return Usage{Tokens: tokens, CostUSDMicros: price.CostMicros(counts)}
}

func (m *nodeMeter) await(ctx context.Context, thread *agent.Thread, prompt string) error {
	updates := thread.Subscribe()
	defer func() { thread.Unsubscribe(updates) }()
	if err := thread.Submit(ctx, agent.Input{Kind: agent.InputPrompt, Text: prompt}); err != nil {
		return fmt.Errorf("submit prompt: %w", err)
	}
	for {
		status, err := thread.Status()
		if err != nil || (!status.Busy && status.Turn == "") {
			return err
		}
		select {
		case update := <-updates:
			if err := m.observe(thread, updates, update); err != nil {
				thread.Interrupt()
				return err
			}
		case <-ctx.Done():
			thread.Interrupt()
			return context.Cause(ctx)
		}
	}
}

func (m *nodeMeter) observe(thread *agent.Thread, updates <-chan agent.Update, update agent.Update) error {
	if update.Kind == agent.UpdateApproval {
		return thread.CannotAnswerApproval(update.Approval.RequestID, updates)
	}
	if update.Kind == agent.UpdateQuestion {
		return thread.CannotAnswerQuestion(update.Question.RequestID, updates)
	}
	message, ok := update.Event.(event.AssistantMessage)
	if update.Kind != agent.UpdateEvent || !ok {
		return nil
	}
	m.used = m.used.plus(usageOf(m.price, message.Usage))
	if !m.used.within(m.limit) {
		return errJobBudget
	}
	return nil
}

func nodeOutcome(thread *agent.Thread, price model.Price) (string, Usage, error) {
	records, _, err := thread.Records()
	if err != nil {
		return "", Usage{}, fmt.Errorf("read thread: %w", err)
	}
	var used Usage
	var last event.AssistantMessage
	for i := range records {
		message, ok := records[i].Event.(event.AssistantMessage)
		if !ok {
			continue
		}
		used = used.plus(usageOf(price, message.Usage))
		if message.Text != "" || message.TextBlob != nil {
			last = message
		}
	}
	text, err := thread.LoadText(last.Text, last.TextBlob)
	return text, used, errors.Join(turnFailure(records), err)
}

func turnFailure(records []event.Seqd) error {
	for i := range records {
		completed, ok := records[i].Event.(event.TurnCompleted)
		if !ok || completed.Status == "completed" {
			continue
		}
		if completed.Error == "" {
			return fmt.Errorf("daltoki: node turn %s", completed.Status)
		}
		return fmt.Errorf("daltoki: node turn %s: %s", completed.Status, completed.Error)
	}
	return nil
}
