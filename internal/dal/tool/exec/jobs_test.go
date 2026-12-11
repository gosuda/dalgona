package exec

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestExecBackgroundJobPollRenewAndStop(t *testing.T) {
	env, et := setupBackgroundExecTest(t)
	started := mustExecCall(t, et, env, "bg-1", `{"command":"echo started-bg; sleep 10","background":true,"lease_ms":2000}`)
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
		args := fmt.Sprintf(`{"command":"echo %s; sleep 10","background":true,"job_id":%q,"lease_ms":5000}`, id, id)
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
