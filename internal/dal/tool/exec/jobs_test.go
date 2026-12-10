package exec

import (
	"encoding/json/jsontext"
	"fmt"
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
