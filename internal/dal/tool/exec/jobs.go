package exec

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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
	ready    chan struct{}
	started  bool
	id       string
	command  string
	run      runner.Runner
	sandbox  runner.Sandbox
	offset   int64
	lease    time.Duration
	deadline time.Time
	timer    *time.Timer
	timerGen uint64
	expired  bool
	stopped  bool
	done     bool
	exit     *runner.Exit
}

type JobTable struct {
	mu           sync.Mutex
	closed       chan struct{}
	stops        sync.WaitGroup
	launching    int
	missingExit  bool
	active       map[string]*bgJob
	expired      map[string]*bgJob
	expiring     map[string]chan error
	expiryErrors []error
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
	table := t.ensureJobs()
	table.mu.Lock()
	if done := table.closed; done != nil {
		table.mu.Unlock()
		<-done
		return table.takeStopStatus()
	}
	table.closed = make(chan struct{})
	table.mu.Unlock()
	defer close(table.closed)
	jobs, expiring, errs := table.drainAll()
	if err := t.closeJobs(jobs); err != nil {
		errs = append(errs, err)
	}
	for _, id := range slices.Sorted(maps.Keys(expiring)) {
		if err := <-expiring[id]; err != nil {
			errs = append(errs, err)
		}
	}
	table.stops.Wait()
	if err := table.takeStopStatus(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

type stopTarget struct {
	run     runner.Runner
	id      string
	offset  int64
	termErr error
}

func (t *Tool) closeJobs(jobs []*bgJob) error {
	targets, launchErr := claimJobStops(jobs)
	if len(targets) == 0 {
		return launchErr
	}
	signalAllTerm(targets)
	grace := cmp.Or(t.grace, 5*time.Second)
	killWait := cmp.Or(t.killWait, 5*time.Second)
	graceDeadline := time.Now().Add(grace)
	graceCtx, cancelGrace := context.WithDeadline(context.Background(), graceDeadline)
	defer cancelGrace()
	killCtx, cancelKill := context.WithDeadline(context.Background(), graceDeadline.Add(killWait))
	defer cancelKill()
	return errors.Join(launchErr, awaitAllExits(graceCtx, killCtx, killWait, targets))
}

func claimJobStops(jobs []*bgJob) ([]stopTarget, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rpcOpTimeout)
	defer cancel()
	var errs []error
	targets := make([]stopTarget, 0, len(jobs))
	for _, job := range jobs {
		if err := job.awaitStartForStop(ctx); err != nil {
			errs = append(errs, err)
			continue
		}
		if target, ok := claimJobStop(job); ok {
			targets = append(targets, target)
		}
	}
	return targets, errors.Join(errs...)
}

func (job *bgJob) awaitStartForStop(ctx context.Context) error {
	select {
	case <-job.ready:
		return nil
	case <-ctx.Done():
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	select {
	case <-job.ready:
		return nil
	default:
		job.stopped = true
		return fmt.Errorf("exec: waiting for start of %q: %w", job.id, ctx.Err())
	}
}

func claimJobStop(job *bgJob) (stopTarget, bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.timer != nil {
		job.timer.Stop()
	}
	if job.done {
		return stopTarget{}, false
	}
	job.stopped = true
	job.done = true
	return stopTarget{
		run:    job.run,
		id:     job.id,
		offset: job.offset,
	}, true
}

func signalAllTerm(targets []stopTarget) {
	var wg sync.WaitGroup
	for i := range targets {
		wg.Go(func() {
			targets[i].termErr = signalProcess(context.Background(), targets[i].run, targets[i].id, runner.SignalTerm)
		})
	}
	wg.Wait()
}

func awaitAllExits(graceCtx, killCtx context.Context, killWait time.Duration, targets []stopTarget) error {
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Go(func() {
			errs[i] = awaitTargetExit(graceCtx, killCtx, killWait, target)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func awaitTargetExit(graceCtx, killCtx context.Context, killWait time.Duration, target stopTarget) error {
	for {
		if graceCtx.Err() != nil {
			return errors.Join(target.termErr, killTargetAndAwait(killCtx, killWait, target))
		}
		current, readErr := readOnce(graceCtx, target.run, target.id, target.offset)
		if readErr == nil && current.Exit != nil {
			return target.termErr
		}
		if target.termErr != nil || graceCtx.Err() != nil || sleep(graceCtx, exitPollDelay) != nil {
			return errors.Join(target.termErr, killTargetAndAwait(killCtx, killWait, target))
		}
	}
}

func killTargetAndAwait(killCtx context.Context, killWait time.Duration, target stopTarget) error {
	killErr := signalProcess(context.WithoutCancel(killCtx), target.run, target.id, runner.SignalKill)
	waitCtx, cancel := context.WithTimeout(killCtx, killWait)
	defer cancel()
	for {
		if waitCtx.Err() != nil {
			return errors.Join(killErr, errNoExit)
		}
		current, readErr := readOnce(waitCtx, target.run, target.id, target.offset)
		if readErr == nil && current.Exit != nil {
			return killErr
		}
		if waitCtx.Err() != nil || sleep(waitCtx, exitPollDelay) != nil {
			return errors.Join(killErr, readErr, errNoExit)
		}
	}
}

func (t *Tool) startBackground(ctx context.Context, run runner.Runner, spec runner.ProcessSpec, command string, lease time.Duration) (tool.Result, error) {
	table := t.ensureJobs()
	lease = clampLease(lease)
	spec.Lease = lease
	job := &bgJob{
		id:      spec.ID,
		command: command,
		run:     run,
		sandbox: spec.Sandbox,
		lease:   lease,
		ready:   make(chan struct{}),
	}
	if err := table.reserve(spec.ID, job); err != nil {
		return tool.Result{}, err
	}
	err := run.Start(ctx, spec)
	stop := t.finishLaunch(table, job, err)
	if err != nil {
		return startFailure(ctx, err)
	}
	if stop {
		defer table.releaseLaunch(job)
		return tool.Result{}, errors.Join(context.Canceled, t.stopJob(context.WithoutCancel(ctx), job))
	}
	out := fmt.Sprintf("job_id=%s status=running lease_ms=%d", job.id, lease.Milliseconds())
	return tool.Result{Output: []byte(out), OK: true}, nil
}

func (t *Tool) finishLaunch(table *JobTable, job *bgJob, err error) bool {
	job.mu.Lock()
	defer job.mu.Unlock()
	defer close(job.ready)
	job.started = err == nil
	if job.started && job.stopped {
		return true
	}
	table.releaseLaunch(job)
	if !job.started {
		job.done = true
		return false
	}
	job.deadline = time.Now().Add(job.lease)
	t.replaceJobTimerLocked(job, job.lease)
	return false
}

func (t *Tool) expireJob(job *bgJob, gen uint64) {
	job.mu.Lock()
	if job.done || job.stopped || job.expired || job.timerGen != gen {
		job.mu.Unlock()
		return
	}
	if remaining := time.Until(job.deadline); remaining > 0 {
		t.replaceJobTimerLocked(job, remaining)
		job.mu.Unlock()
		return
	}
	table := t.ensureJobs()
	result := table.markExpired(job.id, job)
	if result == nil {
		job.mu.Unlock()
		return
	}
	job.expired = true
	job.done = true
	run, id, offset := job.run, job.id, job.offset
	job.mu.Unlock()
	termErr := signalProcess(context.Background(), run, id, runner.SignalTerm)
	_, waitErr := t.awaitExit(context.Background(), run, id, offset, termErr)
	table.finishExpiry(id, result, errors.Join(termErr, waitErr))
}

func (job *bgJob) launched() bool {
	select {
	case <-job.ready:
		return job.started
	default:
		return false
	}
}

func (t *Tool) pollBackground(ctx context.Context, args arguments) (tool.Result, error) {
	if args.jobID == "" {
		return tool.Result{}, errors.New("exec: poll requires job_id")
	}
	table := t.ensureJobs()
	job, ok := table.lookup(args.jobID)
	if !ok || !job.launched() {
		return tool.Result{}, fmt.Errorf("exec: unknown background job %q", args.jobID)
	}
	target := t.beginPoll(job, args.lease)
	if target.renew {
		_ = runner.RenewProcessLease(ctx, target.run, target.id, target.lease)
	}
	out, err := runner.ReadProcessPage(ctx, target.run, target.id, target.offset, runner.MaxProcessPageBytes)
	if err != nil {
		return tool.Result{}, fmt.Errorf("exec: poll %s: %w", target.id, err)
	}
	result, shouldRemove := t.finishPoll(job, target.offset, out)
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

func (t *Tool) beginPoll(job *bgJob, lease time.Duration) pollTarget {
	job.mu.Lock()
	defer job.mu.Unlock()
	if lease > 0 {
		job.lease = clampLease(lease)
	}
	renew := !job.done && !job.expired && !job.stopped && job.lease > 0
	if renew {
		t.resetJobTimerLocked(job, job.lease)
	}
	return pollTarget{
		run:    job.run,
		id:     job.id,
		offset: job.offset,
		lease:  job.lease,
		renew:  renew,
	}
}

func (t *Tool) finishPoll(job *bgJob, readOffset int64, out runner.Output) (tool.Result, bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	next := max(out.Next, readOffset+int64(len(out.Data)))
	more := len(out.Data) == runner.MaxProcessPageBytes && next > readOffset
	job.offset = max(job.offset, next)
	t.applyPollTransition(job, out.Exit, more)
	return formatPollResult(job, out.Data), job.done && !more
}

func (t *Tool) applyPollTransition(job *bgJob, exit *runner.Exit, more bool) {
	if exit != nil && !more {
		job.exit = exit
		job.done = true
		if job.timer != nil {
			job.timer.Stop()
		}
		return
	}
	if !job.done && !job.expired && !job.stopped {
		t.resetJobTimerLocked(job, job.lease)
	}
}

func (t *Tool) resetJobTimerLocked(job *bgJob, lease time.Duration) {
	if lease <= 0 {
		return
	}
	job.deadline = time.Now().Add(lease)
	if job.timer == nil {
		return
	}
	if job.timer.Reset(lease) {
		return
	}
	t.replaceJobTimerLocked(job, lease)
}

func (t *Tool) replaceJobTimerLocked(job *bgJob, wait time.Duration) {
	if job.timer != nil {
		job.timer.Stop()
	}
	job.timerGen++
	gen := job.timerGen
	job.timer = time.AfterFunc(wait, func() { t.expireJob(job, gen) })
}

func (t *Tool) stopBackground(ctx context.Context, jobID string) (tool.Result, error) {
	if jobID == "" {
		return tool.Result{}, errors.New("exec: stop requires job_id")
	}
	table := t.ensureJobs()
	job, ok := table.take(jobID)
	if !ok {
		return tool.Result{}, fmt.Errorf("exec: unknown background job %q", jobID)
	}
	defer table.stops.Done()
	if err := t.stopJob(ctx, job); err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Output: []byte("job_id=" + jobID + " status=stopped"), OK: true}, nil
}

func (t *Tool) stopJob(ctx context.Context, job *bgJob) error {
	wait, cancel := context.WithTimeout(ctx, rpcOpTimeout)
	err := job.awaitStartForStop(wait)
	cancel()
	if err != nil {
		return err
	}
	if !job.started {
		return fmt.Errorf("exec: unknown background job %q", job.id)
	}
	target, ok := claimJobStop(job)
	if !ok {
		return nil
	}
	termErr := signalProcess(ctx, target.run, target.id, runner.SignalTerm)
	out, waitErr := t.awaitExit(ctx, target.run, target.id, target.offset, termErr)
	if out.Exit == nil {
		table := t.ensureJobs()
		table.mu.Lock()
		table.missingExit = true
		table.mu.Unlock()
	}
	return errors.Join(termErr, waitErr)
}

func (t *Tool) listBackground() tool.Result {
	jobs := t.ensureJobs().snapshotSorted()
	lines := make([]string, 0, len(jobs))
	for _, job := range jobs {
		if job.launched() {
			lines = append(lines, formatJobSummary(job))
		}
	}
	if len(lines) == 0 {
		return tool.Result{Output: []byte("no active background jobs"), OK: true}
	}
	return tool.Result{Output: []byte(strings.Join(lines, "\n")), OK: true}
}

func (j *JobTable) reserve(id string, job *bgJob) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed != nil {
		return fmt.Errorf("exec: background job %q: %w", id, context.Canceled)
	}
	if _, used := j.usedIDs[id]; used {
		return fmt.Errorf("exec: background job %q already exists", id)
	}
	if len(j.active) >= maxBackgroundJobs {
		return fmt.Errorf("exec: background job limit (%d) reached", maxBackgroundJobs)
	}
	j.launching++
	j.active[id] = job
	j.usedIDs[id] = struct{}{}
	return nil
}

func (j *JobTable) releaseLaunch(job *bgJob) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.launching--
	if !job.started {
		delete(j.active, job.id)
		delete(j.usedIDs, job.id)
	}
}

func (j *JobTable) takeStopStatus() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.launching != 0 {
		return errors.New("exec: background launch cleanup is pending")
	}
	if j.missingExit {
		j.missingExit = false
		return errNoExit
	}
	return nil
}

func (j *JobTable) markExpired(id string, job *bgJob) chan error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.active[id]; !ok {
		return nil
	}
	if j.expiring == nil {
		j.expiring = make(map[string]chan error)
	}
	result := make(chan error, 1)
	j.expiring[id] = result
	delete(j.active, id)
	j.expired[id] = job
	j.expiredOrder = append(j.expiredOrder, id)
	for len(j.expired) > maxBackgroundJobs && len(j.expiredOrder) > 0 {
		oldest := j.expiredOrder[0]
		j.expiredOrder = j.expiredOrder[1:]
		delete(j.expired, oldest)
	}
	return result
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
	job, ok := j.active[id]
	if ok {
		delete(j.active, id)
	} else {
		job, ok = j.expired[id]
		delete(j.expired, id)
	}
	if ok {
		j.stops.Add(1)
	}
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

func (j *JobTable) finishExpiry(id string, result chan error, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.expiring[id] == result {
		delete(j.expiring, id)
		if err != nil {
			j.expiryErrors = append(j.expiryErrors, err)
		}
	} else {
		result <- err
	}
}

func (j *JobTable) drainAll() ([]*bgJob, map[string]chan error, []error) {
	j.mu.Lock()
	list := j.allLocked()
	clear(j.active)
	clear(j.expired)
	j.expiredOrder = nil
	expiring := j.expiring
	j.expiring = nil
	errs := j.expiryErrors
	j.expiryErrors = nil
	j.mu.Unlock()
	return list, expiring, errs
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
