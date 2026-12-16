package exec

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/hosttest"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestExecBackgroundJobPollRenewAndStop(t *testing.T) {
	env, et := setupBackgroundExecTest(t)
	started := mustExecCall(t, et, env, "bg-1", fmt.Sprintf(`{"command":%q,"background":true,"lease_ms":2000}`, hosttest.Command(t, "print", "started-bg", "sleep", "10s")))
	if !started.OK || !strings.Contains(string(started.Output), "job_id=bg-1") {
		t.Fatalf("start bg = %+v", started)
	}
	listed := mustExecCall(t, et, env, "bg-list", `{"action":"list"}`)
	if !strings.Contains(string(listed.Output), "job_id=bg-1") {
		t.Fatalf("list bg = %+v", listed)
	}
	polled := pollUntilContains(t, et, env, "bg-1", "started-bg")
	if !strings.Contains(string(polled.Output), "started-bg") {
		t.Fatalf("polled output = %q, want started-bg", polled.Output)
	}
	stopped := mustExecCall(t, et, env, "bg-stop", `{"action":"stop","job_id":"bg-1"}`)
	if !stopped.OK || !strings.Contains(string(stopped.Output), "status=stopped") {
		t.Fatalf("stop bg = %+v", stopped)
	}
}

func setupBackgroundExecTest(t *testing.T) (tool.Env, *Tool) {
	t.Helper()
	local, err := runner.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	et := New()
	t.Cleanup(func() { _ = et.Close() })
	return tool.Env{
		Runner:  local,
		Cwd:     t.TempDir(),
		Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
	}, et
}

func mustExecCall(t *testing.T, et *Tool, env tool.Env, id, rawArgs string) tool.Result {
	t.Helper()
	res, err := et.Run(t.Context(), tool.Call{ID: id, Args: jsontext.Value(rawArgs)}, env)
	if err != nil {
		t.Fatalf("exec %s: %v", id, err)
	}
	return res
}

func pollUntilContains(t *testing.T, et *Tool, env tool.Env, jobID, want string) tool.Result {
	t.Helper()
	var polled tool.Result
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		polled = mustExecCall(t, et, env, "bg-poll", `{"action":"poll","job_id":"`+jobID+`"}`)
		if strings.Contains(string(polled.Output), want) {
			return polled
		}
		time.Sleep(20 * time.Millisecond)
	}
	return polled
}

func TestExecBackgroundJobExpiresWhenLeaseElapses(t *testing.T) {
	local, err := runner.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()

	et := New()
	defer func() { _ = et.Close() }()

	env := tool.Env{
		Runner:  local,
		Cwd:     t.TempDir(),
		Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
	}
	_, err = et.Run(t.Context(), tool.Call{
		ID:   "bg-exp",
		Args: jsontext.Value(`{"command":"sleep 30","background":true,"lease_ms":100}`),
	}, env)
	if err != nil {
		t.Fatalf("start bg: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	polled, pollErr := et.Run(t.Context(), tool.Call{
		ID:   "bg-exp-poll",
		Args: jsontext.Value(`{"action":"poll","job_id":"bg-exp"}`),
	}, env)
	if pollErr != nil {
		t.Fatalf("poll: %v", pollErr)
	}
	if !strings.Contains(string(polled.Output), "status=expired") {
		t.Fatalf("polled output = %q, want status=expired", polled.Output)
	}
}

func TestExecBackgroundConcurrentPollListStopNoDeadlock(t *testing.T) {
	env, et := setupBackgroundExecTest(t)
	for _, id := range []string{"bg-a", "bg-b", "bg-c"} {
		args := fmt.Sprintf(`{"command":%q,"background":true,"job_id":%q,"lease_ms":5000}`, hosttest.Command(t, "print", id, "sleep", "10s"), id)
		if res := mustExecCall(t, et, env, id, args); !res.OK {
			t.Fatalf("start %s = %+v", id, res)
		}
	}
	if res := mustExecCall(t, et, env, "bg-fast", `{"command":"echo fast-done","background":true,"job_id":"bg-fast","lease_ms":5000}`); !res.OK {
		t.Fatalf("start bg-fast = %+v", res)
	}
	var wg sync.WaitGroup
	runConcurrentLoop(&wg, 20, func(i int) {
		_, _ = et.Run(t.Context(), tool.Call{ID: fmt.Sprintf("list-%d", i), Args: jsontext.Value(`{"action":"list"}`)}, env)
	})
	runConcurrentLoop(&wg, 20, func(i int) {
		_, _ = et.Run(t.Context(), tool.Call{ID: fmt.Sprintf("pa-%d", i), Args: jsontext.Value(`{"action":"poll","job_id":"bg-a"}`)}, env)
	})
	runConcurrentLoop(&wg, 20, func(i int) {
		_, _ = et.Run(t.Context(), tool.Call{ID: fmt.Sprintf("pf-%d", i), Args: jsontext.Value(`{"action":"poll","job_id":"bg-fast"}`)}, env)
	})
	runConcurrentLoop(&wg, 1, func(_ int) {
		_, _ = et.Run(t.Context(), tool.Call{ID: "stop-c", Args: jsontext.Value(`{"action":"stop","job_id":"bg-c"}`)}, env)
	})
	wg.Wait()
	_ = mustExecCall(t, et, env, "stop-a", `{"action":"stop","job_id":"bg-a"}`)
	_ = mustExecCall(t, et, env, "stop-b", `{"action":"stop","job_id":"bg-b"}`)
}

func runConcurrentLoop(wg *sync.WaitGroup, count int, fn func(int)) {
	wg.Go(func() {
		for i := range count {
			fn(i)
		}
	})
}

func TestExecForegroundIgnoresJobIDAndExpiredReleasesActiveSlot(t *testing.T) {
	env, et := setupBackgroundExecTest(t)
	first := mustExecCall(t, et, env, "fg-1", `{"command":"echo first-fg","job_id":"shared-id"}`)
	second := mustExecCall(t, et, env, "fg-2", `{"command":"echo second-fg","job_id":"shared-id"}`)
	if !strings.Contains(string(first.Output), "first-fg") || !strings.Contains(string(second.Output), "second-fg") {
		t.Fatalf("foreground outputs = (%q, %q)", first.Output, second.Output)
	}
	_ = mustExecCall(t, et, env, "bg-1", `{"command":"sleep 10","background":true,"job_id":"dup-bg","lease_ms":5000}`)
	if _, err := et.Run(t.Context(), tool.Call{
		ID:   "bg-2",
		Args: jsontext.Value(`{"command":"sleep 10","background":true,"job_id":"dup-bg","lease_ms":5000}`),
	}, env); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate bg job_id err = %v, want already exists", err)
	}
	_ = mustExecCall(t, et, env, "bg-short", `{"command":"sleep 10","background":true,"job_id":"short-bg","lease_ms":60}`)
	time.Sleep(220 * time.Millisecond)
	et.jobs.mu.Lock()
	_, stillActive := et.jobs.active["short-bg"]
	et.jobs.mu.Unlock()
	if stillActive {
		t.Fatal("expired job still occupies active slot")
	}
	polled := mustExecCall(t, et, env, "poll-short", `{"action":"poll","job_id":"short-bg"}`)
	if !strings.Contains(string(polled.Output), "status=expired") {
		t.Fatalf("polled expired = %q, want status=expired", polled.Output)
	}
}

type pagedExitedRunner struct {
	mu      sync.Mutex
	outputs map[string][]byte
	exits   map[string]*runner.Exit
}

func newPagedExitedRunner() *pagedExitedRunner {
	return &pagedExitedRunner{
		outputs: make(map[string][]byte),
		exits:   make(map[string]*runner.Exit),
	}
}

func (r *pagedExitedRunner) Start(_ context.Context, _ runner.ProcessSpec) error { return nil }

func (r *pagedExitedRunner) Read(ctx context.Context, id string, offset int64) (runner.Output, error) {
	return r.ReadPage(ctx, id, offset, runner.MaxProcessPageBytes)
}

func (r *pagedExitedRunner) ReadPage(_ context.Context, id string, offset, limit int64) (runner.Output, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := r.outputs[id]
	if offset >= int64(len(data)) {
		return runner.Output{Next: int64(len(data)), Exit: r.exits[id]}, nil
	}
	end := min(offset+limit, int64(len(data)))
	chunk := bytes.Clone(data[offset:end])
	return runner.Output{Data: chunk, Next: end, Exit: r.exits[id]}, nil
}

func (r *pagedExitedRunner) Signal(_ context.Context, _ string, _ runner.Signal) error { return nil }

func (r *pagedExitedRunner) ReadFile(_ context.Context, _ string) ([]byte, error) {
	return nil, fs.ErrNotExist
}

func (r *pagedExitedRunner) WriteFile(_ context.Context, _ string, _ []byte, _ fs.FileMode) error {
	return nil
}

func (r *pagedExitedRunner) Stat(_ context.Context, _ string) (runner.FileInfo, error) {
	return runner.FileInfo{}, fs.ErrNotExist
}

func (r *pagedExitedRunner) ReadDir(_ context.Context, _ string) ([]runner.FileInfo, error) {
	return nil, nil
}
func (r *pagedExitedRunner) Remove(_ context.Context, _ string) error { return nil }
func (r *pagedExitedRunner) Close() error                             { return nil }

func TestExecBackgroundExitedJobDrainsMultiplePagesBeforeRemoval(t *testing.T) {
	fake := newPagedExitedRunner()
	page := int(runner.MaxProcessPageBytes)
	payload := append(bytes.Repeat([]byte("A"), page), bytes.Repeat([]byte("B"), page)...)
	payload = append(payload, []byte("TAIL-MARKER-12345")...)
	fake.outputs["multi"] = payload
	fake.exits["multi"] = &runner.Exit{Code: 7}
	fake.outputs["exact"] = bytes.Repeat([]byte("E"), page)
	fake.exits["exact"] = &runner.Exit{Code: 0}

	et := New()
	t.Cleanup(func() { _ = et.Close() })
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	assertMultiPageDrain(t, et, env, multiPageExpect{jobID: "multi", want: payload, exitCode: 7})
	assertExactBoundaryDrain(t, et, env, "exact", page)
}

type multiPageExpect struct {
	jobID    string
	want     []byte
	exitCode int
}

func assertMultiPageDrain(t *testing.T, et *Tool, env tool.Env, exp multiPageExpect) {
	t.Helper()
	_ = mustExecCall(t, et, env, exp.jobID, `{"command":"gen","background":true,"job_id":"`+exp.jobID+`","lease_ms":5000}`)
	var collected bytes.Buffer
	var last tool.Result
	for i := range 3 {
		last = mustExecCall(t, et, env, fmt.Sprintf("p-%d", i), `{"action":"poll","job_id":"`+exp.jobID+`"}`)
		header, body, _ := strings.Cut(string(last.Output), "\n")
		collected.WriteString(body)
		if i < 2 && strings.Contains(header, "status=exited") {
			t.Fatalf("page %d reported exited before draining remaining bytes: %q", i, header)
		}
	}
	if !bytes.Equal(collected.Bytes(), exp.want) {
		t.Fatalf("drained %d bytes, want %d", collected.Len(), len(exp.want))
	}
	if last.ExitCode == nil || *last.ExitCode != exp.exitCode || last.OK {
		t.Fatalf("final page result = %+v, want exit_code=%d OK=false", last, exp.exitCode)
	}
	if _, err := et.Run(t.Context(), tool.Call{ID: "after", Args: jsontext.Value(`{"action":"poll","job_id":"` + exp.jobID + `"}`)}, env); err == nil {
		t.Fatal("poll after full drain succeeded, want unknown background job error")
	}
}

func assertExactBoundaryDrain(t *testing.T, et *Tool, env tool.Env, jobID string, page int) {
	t.Helper()
	_ = mustExecCall(t, et, env, jobID, `{"command":"gen-exact","background":true,"job_id":"`+jobID+`","lease_ms":5000}`)
	first := mustExecCall(t, et, env, "e-1", `{"action":"poll","job_id":"`+jobID+`"}`)
	_, body, _ := strings.Cut(string(first.Output), "\n")
	if len(body) != page {
		t.Fatalf("exact page 1 len = %d, want %d", len(body), page)
	}
	second := mustExecCall(t, et, env, "e-2", `{"action":"poll","job_id":"`+jobID+`"}`)
	if !strings.Contains(string(second.Output), "status=exited exit_code=0") || !second.OK {
		t.Fatalf("exact page 2 = %+v, want status=exited exit_code=0 OK=true", second)
	}
	if _, err := et.Run(t.Context(), tool.Call{ID: "e-3", Args: jsontext.Value(`{"action":"poll","job_id":"` + jobID + `"}`)}, env); err == nil {
		t.Fatal("poll after exact-boundary drain succeeded, want unknown background job error")
	}
}

type bgCloseTestRunner struct {
	runner.Runner
	mu         sync.Mutex
	ignoreKill bool
	events     []string
	signals    map[string][]runner.Signal
	killed     map[string]bool
}

func newBGCloseTestRunner(ignoreKill bool) *bgCloseTestRunner {
	return &bgCloseTestRunner{
		ignoreKill: ignoreKill,
		signals:    make(map[string][]runner.Signal),
		killed:     make(map[string]bool),
	}
}

func (r *bgCloseTestRunner) Start(context.Context, runner.ProcessSpec) error { return nil }

func (r *bgCloseTestRunner) Signal(_ context.Context, id string, signal runner.Signal) error {
	r.mu.Lock()
	r.signals[id] = append(r.signals[id], signal)
	r.events = append(r.events, fmt.Sprintf("%s:%d", id, signal))
	if signal == runner.SignalKill {
		r.killed[id] = true
	}
	r.mu.Unlock()
	return nil
}

func (r *bgCloseTestRunner) Read(_ context.Context, id string, _ int64) (runner.Output, error) {
	r.mu.Lock()
	exited := !r.ignoreKill && r.killed[id]
	r.mu.Unlock()
	if exited {
		return runner.Output{Exit: &runner.Exit{Code: 137}}, nil
	}
	return runner.Output{Alive: true}, nil
}

func (r *bgCloseTestRunner) Close() error { return nil }

func (r *bgCloseTestRunner) signalCount(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.signals[id])
}

func TestExecBackgroundExpiredTimerCallbackAfterRenewalDoesNotKillJob(t *testing.T) {
	fake := newBGCloseTestRunner(false)
	et := New()
	et.grace = 50 * time.Millisecond
	t.Cleanup(func() { _ = et.Close() })
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	_ = mustExecCall(t, et, env, "renew-race", `{"command":"sleep 30","background":true,"job_id":"renew-race","lease_ms":5000}`)
	job, ok := et.jobs.lookup("renew-race")
	if !ok {
		t.Fatal("missing background job renew-race")
	}

	triggerPendingExpireDuringRenewal(et, job)
	assertJobStillRunning(t, et, env, fake, "renew-race")

	job.mu.Lock()
	job.deadline = time.Now().Add(60 * time.Millisecond)
	currentGen := job.timerGen
	job.mu.Unlock()
	et.expireJob(job, currentGen)
	if count := fake.signalCount("renew-race"); count != 0 {
		t.Fatalf("early expireJob signaled %d times before deadline, want 0", count)
	}
	waitForSignalCount(t, fake, "renew-race", 2, 2*time.Second)
}

func triggerPendingExpireDuringRenewal(et *Tool, job *bgJob) {
	entered := make(chan struct{})
	finished := make(chan struct{})
	job.mu.Lock()
	staleGen := job.timerGen
	job.timer.Stop()
	job.timer = time.AfterFunc(time.Millisecond, func() {
		close(entered)
		et.expireJob(job, staleGen)
		close(finished)
	})
	<-entered
	et.resetJobTimerLocked(job, 5*time.Second)
	job.mu.Unlock()
	<-finished
}

func assertJobStillRunning(t *testing.T, et *Tool, env tool.Env, fake *bgCloseTestRunner, jobID string) {
	t.Helper()
	if count := fake.signalCount(jobID); count != 0 {
		t.Fatalf("job %s received %d signals after renewal, want 0", jobID, count)
	}
	polled := mustExecCall(t, et, env, "poll-"+jobID, `{"action":"poll","job_id":"`+jobID+`"}`)
	if !polled.OK || !strings.Contains(string(polled.Output), "status=running") {
		t.Fatalf("poll %s = %+v, want OK status=running", jobID, polled)
	}
}

func waitForSignalCount(t *testing.T, fake *bgCloseTestRunner, jobID string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fake.signalCount(jobID) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s signal count = %d, want >= %d", jobID, fake.signalCount(jobID), want)
}

func TestExecCloseWaitsForExpiringJobExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newBGCloseTestRunner(false)
		et := New()
		et.grace = time.Second
		env := tool.Env{Runner: fake, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
		mustExecCall(t, et, env, "expiring", `{"command":"sleep 30","background":true,"lease_ms":50}`)
		time.Sleep(minLeaseDuration)
		defer time.Sleep(2 * time.Second)
		synctest.Wait()
		if fake.signalCount("expiring") != 1 {
			t.Fatal("expected expiry to be waiting for TERM")
		}
		if err := et.Close(); err != nil {
			t.Fatal(err)
		}
		if fake.signalCount("expiring") != 2 {
			t.Fatal("Close returned before expiry killed the running job")
		}
	})
}

func backgroundState(t *testing.T, run runner.Runner, id string) runner.Output {
	t.Helper()
	out, err := run.Read(t.Context(), id, 0)
	if err != nil {
		t.Fatalf("read background job %s: %v", id, err)
	}
	return out
}

func TestExecCloseWaitsForSharedExpiryAndReportsFailureOnce(t *testing.T) {
	synctest.Test(t, checkSharedExpiryClose)
}

func checkSharedExpiryClose(t *testing.T) {
	jobs := NewJobTable()
	first, second := NewWithJobs(jobs), NewWithJobs(jobs)
	run := delayedTermFailure{newBGCloseTestRunner(false), 200 * time.Millisecond, fs.ErrPermission}
	env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	mustExecCall(t, first, env, "expiring", `{"command":"sleep 30","background":true,"lease_ms":50}`)
	<-time.After(200 * time.Millisecond)
	synctest.Wait()
	list := mustExecCall(t, first, env, "list", `{"action":"list"}`)
	if !strings.Contains(string(list.Output), "status=expired") {
		t.Errorf("before Close: expected expired job, got %q", list.Output)
	}

	firstDone := make(chan error, 1)
	go func() { firstDone <- first.Close() }()
	synctest.Wait()
	if out := backgroundState(t, run, "expiring"); !out.Alive {
		t.Errorf("before second Close: expected live job, got %+v", out)
	}
	if err := second.Close(); err != nil {
		t.Errorf("second Close replayed expiry failure: %v", err)
	}
	if out := backgroundState(t, run, "expiring"); out.Exit == nil {
		t.Errorf("second Close returned before expiry exit: %+v", out)
	}
	if err := <-firstDone; !errors.Is(err, run.failure) || strings.Count(err.Error(), run.failure.Error()) != 1 {
		t.Errorf("first Close = %v, want expiry TERM failure once", err)
	}
	if err := first.Close(); err != nil {
		t.Errorf("later Close replayed expiry failure: %v", err)
	}
}

func TestExecCloseStopsBackgroundJobsConcurrentlyUnderSharedDeadline(t *testing.T) {
	fake := newBGCloseTestRunner(false)
	et := New()
	et.grace = 150 * time.Millisecond
	et.killWait = 150 * time.Millisecond
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	const jobCount = 6
	for i := range jobCount {
		id := fmt.Sprintf("close-%d", i)
		args := fmt.Sprintf(`{"command":"sleep 30","background":true,"job_id":%q,"lease_ms":5000}`, id)
		_ = mustExecCall(t, et, env, id, args)
	}

	started := time.Now()
	if err := et.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("Close took %s for %d jobs with 150ms grace, want shared grace window", elapsed, jobCount)
	}
	assertAllTermBeforeKill(t, fake, jobCount, "close-")
}

func TestExecCloseBoundedWhenJobsIgnoreKill(t *testing.T) {
	fake := newBGCloseTestRunner(true)
	et := New()
	et.grace = 80 * time.Millisecond
	et.killWait = 80 * time.Millisecond
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	const jobCount = 4
	for i := range jobCount {
		id := fmt.Sprintf("stuck-%d", i)
		args := fmt.Sprintf(`{"command":"sleep 30","background":true,"job_id":%q,"lease_ms":5000}`, id)
		_ = mustExecCall(t, et, env, id, args)
	}

	started := time.Now()
	err := et.Close()
	if !errors.Is(err, errNoExit) {
		t.Fatalf("Close error = %v, want errNoExit", err)
	}
	if elapsed := time.Since(started); elapsed > 450*time.Millisecond {
		t.Fatalf("Close took %s for %d stuck jobs (80ms grace + 80ms killWait), want shared deadline", elapsed, jobCount)
	}
	assertAllTermBeforeKill(t, fake, jobCount, "stuck-")
}

func assertAllTermBeforeKill(t *testing.T, fake *bgCloseTestRunner, count int, prefix string) {
	t.Helper()
	fake.mu.Lock()
	events := slices.Clone(fake.events)
	signals := make(map[string][]runner.Signal, len(fake.signals))
	for id, list := range fake.signals {
		signals[id] = slices.Clone(list)
	}
	fake.mu.Unlock()
	for i := range count {
		requireTermThenKill(t, signals[fmt.Sprintf("%s%d", prefix, i)])
	}
	if len(events) < count {
		t.Fatalf("recorded %d signal events, want at least %d", len(events), count)
	}
	termSuffix := fmt.Sprintf(":%d", runner.SignalTerm)
	for _, ev := range events[:count] {
		if !strings.HasSuffix(ev, termSuffix) {
			t.Fatalf("signal event order = %v, want all %d TERM signals before any KILL", events, count)
		}
	}
}
