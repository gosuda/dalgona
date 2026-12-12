package exec

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	defaultLeaseDuration = 30 * time.Second
	minLeaseDuration     = 50 * time.Millisecond
	maxLeaseDuration     = 10 * time.Minute
	maxBackgroundJobs    = 32
)

type bgJob struct {
	mu       sync.Mutex
	id       string
	command  string
	run      runner.Runner
	sandbox  runner.Sandbox
	offset   int64
	lease    time.Duration
	deadline time.Time
	timer    *time.Timer
	expired  bool
	stopped  bool
	done     bool
	exit     *runner.Exit
}

type JobTable struct {
	mu           sync.Mutex
	active       map[string]*bgJob
	expired      map[string]*bgJob
	expiredOrder []string
	usedIDs      map[string]struct{}
}

func NewJobTable() *JobTable {
	return &JobTable{
		active:  make(map[string]*bgJob),
		expired: make(map[string]*bgJob),
		usedIDs: make(map[string]struct{}),
	}
}

func (t *Tool) ensureJobs() *JobTable {
	t.jobsMu.Lock()
	defer t.jobsMu.Unlock()
	if t.jobs == nil {
		t.jobs = NewJobTable()
	}
	return t.jobs
}

func (t *Tool) Close() error {
	t.jobsMu.Lock()
	table := t.jobs
	t.jobsMu.Unlock()
	if table == nil {
		return nil
	}
	list := table.drainAll()
	var errs []error
	for _, job := range list {
		errs = append(errs, t.stopJob(context.Background(), job))
	}
	return errors.Join(errs...)
}

func (t *Tool) startBackground(ctx context.Context, run runner.Runner, spec runner.ProcessSpec, command string, lease time.Duration) (tool.Result, error) {
	table := t.ensureJobs()
	lease = clampLease(lease)
	spec.Lease = lease
	job := &bgJob{
		id:       spec.ID,
		command:  command,
		run:      run,
		sandbox:  spec.Sandbox,
		lease:    lease,
		deadline: time.Now().Add(lease),
	}
	if err := table.reserve(spec.ID, job); err != nil {
		return tool.Result{}, err
	}
	if err := run.Start(ctx, spec); err != nil {
		table.releaseFailed(spec.ID)
		return startFailure(ctx, err)
	}
	t.armJobTimer(job, lease)
	out := fmt.Sprintf("job_id=%s status=running lease_ms=%d", job.id, lease.Milliseconds())
	return tool.Result{Output: []byte(out), OK: true}, nil
}

func (t *Tool) armJobTimer(job *bgJob, lease time.Duration) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.done || job.stopped || job.expired {
		return
	}
	job.deadline = time.Now().Add(lease)
	job.timer = time.AfterFunc(lease, func() { t.expireJob(job) })
}

func (t *Tool) expireJob(job *bgJob) {
	job.mu.Lock()
	if job.done || job.stopped {
		job.mu.Unlock()
		return
	}
	job.expired = true
	job.done = true
	run, id, offset := job.run, job.id, job.offset
	job.mu.Unlock()
	t.ensureJobs().markExpired(id, job)
	_ = signalProcess(context.Background(), run, id, runner.SignalTerm)
	_, _ = t.awaitExit(context.Background(), run, id, offset, nil)
}

func (t *Tool) pollBackground(ctx context.Context, args arguments) (tool.Result, error) {
	if args.jobID == "" {
		return tool.Result{}, errors.New("exec: poll requires job_id")
	}
	table := t.ensureJobs()
	job, ok := table.lookup(args.jobID)
	if !ok {
		return tool.Result{}, fmt.Errorf("exec: unknown background job %q", args.jobID)
	}
	target := beginPoll(job, args.lease)
	if target.renew {
		_ = runner.RenewProcessLease(ctx, target.run, target.id, target.lease)
	}
	out, err := runner.ReadProcessPage(ctx, target.run, target.id, target.offset, runner.MaxProcessPageBytes)
	if err != nil {
		return tool.Result{}, fmt.Errorf("exec: poll %s: %w", target.id, err)
	}
	result, shouldRemove := finishPoll(job, target.offset, out)
	if shouldRemove {
		table.remove(target.id)
	}
	return result, nil
}

type pollTarget struct {
	run    runner.Runner
	id     string
	offset int64
	lease  time.Duration
	renew  bool
}

func beginPoll(job *bgJob, lease time.Duration) pollTarget {
	job.mu.Lock()
	defer job.mu.Unlock()
	if lease > 0 {
		job.lease = clampLease(lease)
	}
	renew := !job.done && !job.expired && !job.stopped && job.lease > 0
	if renew {
		resetJobTimer(job)
	}
	return pollTarget{
		run:    job.run,
		id:     job.id,
		offset: job.offset,
		lease:  job.lease,
		renew:  renew,
	}
}

func finishPoll(job *bgJob, readOffset int64, out runner.Output) (tool.Result, bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	next := max(out.Next, readOffset+int64(len(out.Data)))
	more := len(out.Data) == runner.MaxProcessPageBytes && next > readOffset
	job.offset = max(job.offset, next)
	applyPollTransition(job, out.Exit, more)
	return formatPollResult(job, out.Data), job.done && !more
}

func applyPollTransition(job *bgJob, exit *runner.Exit, more bool) {
	if exit != nil && !more {
		job.exit = exit
		job.done = true
		if job.timer != nil {
			job.timer.Stop()
		}
		return
	}
	if !job.expired && !job.stopped {
		resetJobTimer(job)
	}
}

func resetJobTimer(job *bgJob) {
	if job.timer != nil {
		job.deadline = time.Now().Add(job.lease)
		job.timer.Reset(job.lease)
	}
}

func (t *Tool) stopBackground(ctx context.Context, jobID string) (tool.Result, error) {
	if jobID == "" {
		return tool.Result{}, errors.New("exec: stop requires job_id")
	}
	job, ok := t.ensureJobs().take(jobID)
	if !ok {
		return tool.Result{}, fmt.Errorf("exec: unknown background job %q", jobID)
	}
	if err := t.stopJob(ctx, job); err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Output: []byte("job_id=" + jobID + " status=stopped"), OK: true}, nil
}

func (t *Tool) stopJob(ctx context.Context, job *bgJob) error {
	job.mu.Lock()
	if job.timer != nil {
		job.timer.Stop()
	}
	if job.done {
		job.mu.Unlock()
		return nil
	}
	job.stopped = true
	job.done = true
	run, id, offset := job.run, job.id, job.offset
	job.mu.Unlock()
	termErr := signalProcess(ctx, run, id, runner.SignalTerm)
	_, waitErr := t.awaitExit(ctx, run, id, offset, termErr)
	return errors.Join(termErr, waitErr)
}

func (t *Tool) listBackground() tool.Result {
	jobs := t.ensureJobs().snapshotSorted()
	if len(jobs) == 0 {
		return tool.Result{Output: []byte("no active background jobs"), OK: true}
	}
	lines := make([]string, 0, len(jobs))
	for _, job := range jobs {
		lines = append(lines, formatJobSummary(job))
	}
	return tool.Result{Output: []byte(strings.Join(lines, "\n")), OK: true}
}

func (j *JobTable) reserve(id string, job *bgJob) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, used := j.usedIDs[id]; used {
		return fmt.Errorf("exec: background job %q already exists", id)
	}
	if len(j.active) >= maxBackgroundJobs {
		return fmt.Errorf("exec: background job limit (%d) reached", maxBackgroundJobs)
	}
	j.active[id] = job
	j.usedIDs[id] = struct{}{}
	return nil
}

func (j *JobTable) releaseFailed(id string) {
	j.mu.Lock()
	delete(j.active, id)
	delete(j.usedIDs, id)
	j.mu.Unlock()
}

func (j *JobTable) markExpired(id string, job *bgJob) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.active[id]; !ok {
		return
	}
	delete(j.active, id)
	j.expired[id] = job
	j.expiredOrder = append(j.expiredOrder, id)
	for len(j.expired) > maxBackgroundJobs && len(j.expiredOrder) > 0 {
		oldest := j.expiredOrder[0]
		j.expiredOrder = j.expiredOrder[1:]
		delete(j.expired, oldest)
	}
}

func (j *JobTable) lookup(id string) (*bgJob, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if job, ok := j.active[id]; ok {
		return job, true
	}
	job, ok := j.expired[id]
	return job, ok
}

func (j *JobTable) take(id string) (*bgJob, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if job, ok := j.active[id]; ok {
		delete(j.active, id)
		return job, true
	}
	job, ok := j.expired[id]
	delete(j.expired, id)
	return job, ok
}

func (j *JobTable) remove(id string) {
	j.mu.Lock()
	delete(j.active, id)
	delete(j.expired, id)
	j.mu.Unlock()
}

func (j *JobTable) allLocked() []*bgJob {
	list := make([]*bgJob, 0, len(j.active)+len(j.expired))
	for _, job := range j.active {
		list = append(list, job)
	}
	for _, job := range j.expired {
		list = append(list, job)
	}
	return list
}

func (j *JobTable) snapshotSorted() []*bgJob {
	j.mu.Lock()
	list := j.allLocked()
	j.mu.Unlock()
	slices.SortFunc(list, func(a, b *bgJob) int { return cmp.Compare(a.id, b.id) })
	return list
}

func (j *JobTable) drainAll() []*bgJob {
	j.mu.Lock()
	list := j.allLocked()
	clear(j.active)
	clear(j.expired)
	j.expiredOrder = nil
	j.mu.Unlock()
	return list
}

func formatJobSummary(job *bgJob) string {
	job.mu.Lock()
	defer job.mu.Unlock()
	status := jobStatus(job)
	remaining := max(time.Until(job.deadline).Milliseconds(), 0)
	if job.done {
		remaining = 0
	}
	return fmt.Sprintf("job_id=%s status=%s lease_remaining_ms=%d command=%s", job.id, status, remaining, job.command)
}

func formatPollResult(job *bgJob, data []byte) tool.Result {
	status := jobStatus(job)
	header := fmt.Sprintf("job_id=%s status=%s", job.id, status)
	result := tool.Result{OK: !job.expired && (job.exit == nil || job.exit.Code == 0)}
	if job.exit != nil {
		header += " exit_code=" + strconv.Itoa(job.exit.Code)
		code := job.exit.Code
		result.ExitCode = &code
	}
	if len(data) == 0 {
		result.Output = []byte(header)
	} else {
		result.Output = []byte(header + "\n" + string(data))
	}
	attachSandboxDenial(&result, job.exit, data, job.sandbox)
	return result
}

func jobStatus(job *bgJob) string {
	switch {
	case job.expired:
		return "expired"
	case job.stopped:
		return "stopped"
	case job.exit != nil:
		return "exited"
	default:
		return "running"
	}
}

func clampLease(lease time.Duration) time.Duration {
	if lease <= 0 {
		return defaultLeaseDuration
	}
	return min(max(lease, minLeaseDuration), maxLeaseDuration)
}

func setLease(result *arguments, value []byte) error {
	milliseconds, err := strconv.ParseInt(string(value), 10, 64)
	if err != nil {
		return fmt.Errorf("parse lease_ms: %w", err)
	}
	if milliseconds < minLeaseDuration.Milliseconds() || milliseconds > maxLeaseDuration.Milliseconds() {
		return fmt.Errorf("lease_ms must be between %d and %d", minLeaseDuration.Milliseconds(), maxLeaseDuration.Milliseconds())
	}
	result.lease = time.Duration(milliseconds) * time.Millisecond
	return nil
}

func effectiveJobID(args arguments, callID string) string {
	if !args.background {
		return callID
	}
	return cmp.Or(strings.TrimSpace(args.jobID), callID)
}
